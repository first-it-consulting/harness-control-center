import { ask } from "./ask.js";
import { dot, listTable, rowMenu, statRow, tabs } from "./components.js";
import { icon } from "./icons.js";
import { allOk, liveText, numBox } from "./numbox.js";
import { headerProblem, nameProblem, urlProblem } from "./textrules.js";
import { NO_AGE, money } from "./format.js";
// Connections: the services models run at (Anthropic, Ollama, oMLX,
// LiteLLM …), laid out like Open WebUI's Connections. A harness picks a
// connection and then one of its models (harness form); here they are
// added, checked, and turned on or off. A connection's key is typed right in its dialog
// and kept as a secret that goes only to that connection's address; the
// agent never sees it. Claude Code speaks Anthropic's Messages API, so a
// connection must offer it.
//
// The page wears two tabs. Models lists every model every connection
// offers, grouped under its connection, with what it costs and who uses
// it; Connections is the list of the connections themselves (add, edit,
// switch off). A price is set on the model's own row (ADR-0030), and the
// runner wears the table the Control Center pushes.

const TYPES = [
  { id: "anthropic", label: "Anthropic", url: "https://api.anthropic.com", placeholder: "https://api.anthropic.com", auth: "apikey", local: false },
  { id: "ollama", label: "Ollama", url: "", placeholder: "http://my-ollama.lan:11434", auth: "none", local: true },
  { id: "omlx", label: "oMLX", url: "", placeholder: "http://mac-studio.lan:4000", auth: "apikey", local: true },
  { id: "litellm", label: "LiteLLM", url: "", placeholder: "http://litellm.lan:4000", auth: "bearer", local: true },
  { id: "lmstudio", label: "LM Studio", url: "", placeholder: "http://my-mac.lan:1234", auth: "none", local: true },
  { id: "openrouter", label: "OpenRouter", url: "https://openrouter.ai/api", placeholder: "https://openrouter.ai/api", auth: "bearer", local: false },
  { id: "other", label: "Other (Anthropic-compatible)", url: "", placeholder: "https://llm.example.com", auth: "bearer", local: false },
];
const typeOf = (id) => TYPES.find((t) => t.id === id) || TYPES[TYPES.length - 1];

// AUTH: how the key travels.
const AUTH = {
  none: { label: "None", header: "", prefix: "" },
  bearer: { label: "Bearer", header: "Authorization", prefix: "Bearer " },
  apikey: { label: "API key", header: "x-api-key", prefix: "" },
  custom: { label: "Custom header", header: "", prefix: "" },
};
const authOf = (c) => {
  if (!c) return "none";
  if (c.header.toLowerCase() === "authorization" && (c.prefix || "").trim().toLowerCase() === "bearer") return "bearer";
  if (c.header.toLowerCase() === "x-api-key" && !c.prefix) return "apikey";
  return "custom";
};

const LEAD = "The language models your agents may think with. A connection is where they live (a service or a machine on your network); each connection offers one or more models.";

// The fold state of the Models tab's groups: which connections wear their
// models folded, remembered per connection name in this browser. A name
// that is absent is open, as a new connection is; the map wears the folded
// names as true.
const FOLD_KEY = "hcc-models-fold";
function foldMap() {
  try {
    const m = JSON.parse(localStorage.getItem(FOLD_KEY) || "{}");
    return m && typeof m === "object" ? m : {};
  } catch { return {}; }
}
function writeFold(m) {
  try { localStorage.setItem(FOLD_KEY, JSON.stringify(m)); } catch { /* private mode */ }
}

// modelNameParts splits a model name at its first "/": the name may
// wrap there and nowhere else. A break at a hyphen cuts a name like
// "Qwen4-35B-A3B-MLX-Serve-8bit" in half and reads as damage; the
// <wbr> between the two nowrap parts is the only break the name takes.
function modelNameParts(h, id) {
  const i = id.indexOf("/");
  if (i < 0) return [h("span", { class: "np" }, id)];
  return [h("span", { class: "np" }, id.slice(0, i + 1)), h("wbr"), h("span", { class: "np" }, id.slice(i + 1))];
}

export async function modelsView(ui) {
  const { h, api, set, show, fail } = ui;
  const page = { ui, providers: [], credentials: [], models: [], today: null, harnesses: [] };
  const stats = h("div", {});
  const tabBar = h("div", {});
  // The groups fold per connection name, remembered in this browser; the
  // table owns the drawing, this owns the state.
  let fold = foldMap();
  const table = listTable(h, {
    searchPlaceholder: "Search models…",
    fold: {
      open: (name) => !fold[name],
      toggle: (name) => { fold[name] = !fold[name]; writeFold(fold); },
      // The folded row counts the offered models, as the stat card does:
      // the "no longer offered" leftovers are kept for cleanup, not
      // offered, and are not counted.
      count: (rows) => rows.filter((r) => r.state !== "gone").length,
    },
    columns: [
      { key: "id", label: "Model", render: (r) => (r.note
        ? h("span", { class: "muted" }, r.note)
        : r.state === "err"
          ? h("span", { class: "muted" }, "The connection did not answer" + (r.err ? ": " + r.err : ""))
          : h("span", { class: "model-cell" },
            r.gone ? h("span", { class: "muted model-name", title: r.id }, modelNameParts(h, r.id))
              : h("b", { class: "model-name", title: r.id }, modelNameParts(h, r.id)),
            r.kind ? h("span", { class: "kind-chip" }, r.kind) : null)) },
      // Connection, price and used-by wear one line each (style.css
      // .col-conn/.col-price/.col-count): at 1280 the chip was broken
      // mid-name, the price's sentence took three lines and the count
      // wrapped to two. The model column takes the slack. The count's
      // nowrap rides on a span: the Credentials page's "Used as" column
      // owns .col-used, and the cell rule wears break-word. The chip
      // ellipsizes a name longer than its column and wears the whole
      // name in its title.
      { key: "pname", label: "Connection", cls: "col-conn",
        render: (r) => h("span", { class: "prov", title: r.pname }, h("span", { class: "prov-name" }, r.pname)) },
      { key: "price", label: "Price per 1M tokens (in / out)", cls: "col-price", render: (r) => priceCell(h, page, r) },
      // A model that is no longer offered has no users to speak of: the
      // cell is a dash unless an agent still uses it, and then the count
      // is what matters.
      { key: "used", label: "Used by", cls: "col-count", render: (r) => h("span", { class: "nowrap" },
        (r.state === "err" || (r.state === "gone" && r.used === 0))
          ? "—" : r.used + (r.used === 1 ? " agent" : " agents")) },
      { key: "state", label: "Status", cls: "col-state", render: (r) => modelPill(h, r) },
      // The switch column keeps a fixed width (style.css .col-show) so
      // its header wraps to at most two lines and the room the model
      // name needs stays free.
      { key: "show", label: "In picker", cls: "col-show", render: (r) => showSwitch(page, r) },
      // No dots here: the rows are the connection's models, and a menu on
      // one of them would read as acting on that model alone. The menu
      // lives on the connection's group row, where its whole reach is
      // visible - see modelRows.
    ],
    rows: [],
    filters: [
      { id: "conn", label: "Connection:", value: "all", options: [{ id: "all", label: "all" }],
        match: (r, v) => v === "all" || r.pname === v },
      { id: "used", label: "Used:", value: "all",
        options: [{ id: "all", label: "all" }, { id: "used", label: "used" }, { id: "unused", label: "unused" }],
        match: (r, v) => v === "all" || (v === "used" ? r.used > 0 : r.used === 0) },
    ],
    empty: "No model matches.",
    none: "No models yet.",
  });
  // Two tabs: the models and the connections. The prices are not a tab of
  // their own any more (ADR-0030): they are a column of the model rows,
  // edited where the models are, and pushed to the runners from here.
  const panels = {
    models: h("div", {}, table.el),
    connections: h("div", {}),
  };
  const TABS = [{ id: "models", label: "Models" }, { id: "connections", label: "Connections" }];
  let tab = "models";
  const pick = (id) => {
    tab = id;
    set(tabBar, tabs(h, TABS, tab, pick));
    panels.models.hidden = tab !== "models";
    panels.connections.hidden = tab !== "connections";
  };
  // The blocks stack with the Agents page's air between them (20px, and
  // the head's and the tabs' own bottom margins out of the way), as its
  // mockup's rhythm has them. The section is the price editor's placing
  // ground: the card is anchored to it, not to the table inside it.
  const root = h("section", { class: "models-root" },
    h("div", { class: "head head-side" },
      h("div", {}, h("h1", {}, "Models"), h("p", { class: "muted" }, LEAD)),
      h("button", { class: "primary", onclick: () => editConnection(page, -1) }, "+ Add connection")),
    stats, tabBar, panels.models, panels.connections);
  page.root = root;
  show(root);
  pick("models");

  // paintStats is the bordered strip of numbers above the tabs: how many
  // connections there are and how many answer, how many models they offer
  // and how many agents think with one, how many connections speak plain
  // http, and what today's runs cost.
  function paintStats() {
    const on = page.providers.filter((p) => !p.disabled).length;
    const off = page.providers.length - on;
    // The stats count what the pickers offer: the listed models minus
    // the hidden ones (the manage view lists everything).
    const hiddenBy = new Map(page.providers.map((p) => [p.name, new Set(p.hiddenModels || [])]));
    const shown = (m) => (m.ok ? m.models.filter((x) => !hiddenBy.get(m.name).has(x.id)) : []);
    // The figure counts what the connections list, hidden ones included -
    // a hidden model is still offered by its connection, just not picked
    // by default; the sub says how many of them the pickers carry. The
    // "no longer offered" leftovers are not listed anywhere and so are
    // not counted.
    const listed = page.models.reduce((n, m) => n + (m.ok ? m.models.length : 0), 0);
    const offered = page.models.reduce((n, m) => n + shown(m).length, 0);
    const offeredIds = new Set();
    for (const m of page.models) for (const x of shown(m)) offeredIds.add(x.id);
    const usedBy = page.harnesses.filter((x) => x.model && offeredIds.has(x.model)).length;
    const plain = page.providers.filter((p) => (p.url || "").startsWith("http://")).length;
    set(stats, statRow(h, [
      { label: "Connections", value: String(page.providers.length),
        sub: page.providers.length === 0 ? "none yet" : on + " on" + (off > 0 ? ", " + off + " switched off" : "") },
      { label: "Models", value: String(listed),
        sub: offered + " in the picker · used by " + usedBy + (usedBy === 1 ? " agent" : " agents") },
      { label: "Unencrypted", value: String(plain), cls: plain > 0 ? "warn" : undefined,
        sub: plain > 0 ? "http in your own network" : "every https" },
      { label: "Spent today",
        value: page.today && page.today.known ? money(page.today.costUSD) : NO_AGE,
        sub: page.today && page.today.known ? "on models with a price" : "a model has no price" },
    ]));
  }

  // paintConnections is the Connections tab: the connections themselves,
  // each row with its edit button and its on-off switch.
  function paintConnections() {
    set(panels.connections, page.providers.length === 0
      ? h("div", { class: "card" }, h("p", { class: "muted" }, "No connections yet. Add the service your models run at with + Add connection."))
      : h("div", { class: "card" }, h("div", { class: "list" }, page.providers.map((p, i) => connectionRow(page, p, i)))));
  }

  // modelRows is the Models tab's rows: one group row per connection,
  // then every model it lists, then the hide list's leftovers - models
  // the connection hides that the server no longer lists, as quiet
  // "no longer offered" rows whose switch can clean them up. A connection
  // that does not answer still wears its group, with one quiet row saying
  // so, so a dead connection is visible instead of missing.
  function modelRows() {
    const rows = [];
    for (const p of page.providers) {
      // The address wears its own piece: at narrow widths it is the one
      // that gives way (it ellipsizes, and its title carries the whole
      // address), so the chip and the group's reload and dots at the row's
      // right end never collide with it.
      const tail = p.disabled ? "switched off" : p.private ? "your network" : null;
      // The connection's own dots live on its group row: every action the
      // menu offers reaches the whole connection and the models under it,
      // and the group row is where that reach is visible.
      const reload = h("button", {
        class: "icon-button grp-reload", type: "button", title: "Reload models", "aria-label": "Reload models",
        onclick: () => reloadOne(page, p.name, reload),
      }, icon("refresh", "grp-reload-ico"));
      rows.push({
        group: p.name, groupSmall: typeOf(p.type).label, groupUrl: p.url || null, groupTail: tail,
        // The chip by the group's name: plain http wears the amber
        // "unencrypted", https the green "encrypted" mirror of it; an
        // address with no scheme wears neither.
        groupChip: (p.url || "").startsWith("http://") ? { text: "unencrypted", cls: "warn" }
          : (p.url || "").startsWith("https://") ? { text: "encrypted", cls: "ok" } : null,
        // The group's own reload sits left of its dots: the connection's
        // list again, without a page reload, spinning while it answers. A
        // switched-off connection wears no reload: it is never asked, and a
        // button that only earns an error is a lie.
        groupAct: h("span", { class: "grp-acts" }, p.disabled ? null : reload,
          rowMenu(h, p.name, connectionMenuItems(page, page.providers.indexOf(p)))),
      });
      const got = page.models.find((m) => m.name === p.name);
      if (got && got.off) {
        // A switched-off connection was never asked: one muted line says
        // so, in place of a red pill and an error the server, being off,
        // cannot answer.
        rows.push({ dim: true, id: "", pname: p.name, price: null, used: 0, state: "off",
          note: "switched off — not asked for its models" });
        continue;
      }
      if (!got || !got.ok) {
        rows.push({ dim: Boolean(p.disabled), id: "", pname: p.name, price: null, used: 0, state: "err", err: got && got.err });
        continue;
      }
      const hidden = new Set(p.hiddenModels || []);
      const listed = new Set();
      const usedBy = (id) => page.harnesses.filter((x) => x.model === id).length;
      for (const m of got.models) {
        listed.add(m.id);
        rows.push({
          dim: Boolean(p.disabled), id: m.id, kind: m.kind || "", pname: p.name,
          hidden: hidden.has(m.id),
          price: priceOf(p, m),
          used: usedBy(m.id),
          state: p.disabled ? "off" : "on",
        });
      }
      for (const id of [...hidden].sort()) {
        if (listed.has(id)) continue;
        rows.push({
          dim: Boolean(p.disabled), id, kind: "", pname: p.name, hidden: true, gone: true,
          price: null,
          used: usedBy(id),
          state: "gone",
        });
      }
    }
    return rows;
  }

  function paint() {
    // A repaint replaces the rows, so the open price editor goes with
    // them: its cell is a detached husk after this.
    closePriceEditor();
    paintStats();
    table.setRows(modelRows());
    table.setOptions("conn", [{ id: "all", label: "all" }, ...page.providers.map((p) => ({ id: p.name, label: p.name }))]);
    paintConnections();
  }
  // save() repaints through the page, so the repaint is part of it.
  page.paint = paint;

  page.reload = async () => {
    let pv, creds, lib, ag;
    try {
      [pv, creds, lib, ag] = await Promise.all([
        api("GET", "/api/providers"),
        api("GET", "/api/credentials").catch(() => ({ credentials: [] })),
        api("GET", "/api/harnesses").catch(() => []),
        api("GET", "/api/agents").catch(() => null),
      ]);
    } catch (err) {
      fail(err);
      return;
    }
    page.providers = pv.providers;
    page.credentials = creds.credentials;
    page.harnesses = Array.isArray(lib) ? lib : [];
    page.today = (ag && ag.today) || null;
    // Every connection that is on is asked for its whole model list (the
    // manage view: everything the server answers, so the table can wear a
    // switch for all of them); one that does not answer wears its error in
    // its own group and leaves the rest alone. A switched-off connection is
    // not asked at all: its server is off, the ask only earns an error, and
    // the page is read often enough that the error would be noise - its
    // group wears one muted line instead.
    page.models = await Promise.all(page.providers.map((p) =>
      p.disabled
        ? Promise.resolve({ name: p.name, ok: false, off: true })
        : api("POST", "/api/providers/" + encodeURIComponent(p.name) + "/models?view=manage")
            .then((v) => ({ name: p.name, ok: true, models: v.models || [] }),
              (err) => ({ name: p.name, ok: false, err: err.message }))));
    paint();
  };
  await page.reload();
}

// modelPill is the status of one model row: what its connection does
// right now - answering, switched off, no longer offered, or not
// answering at all.
function modelPill(h, r) {
  if (r.state === "gone") return h("span", { class: "pill mute" }, dot(h, "n"), "no longer offered");
  const kind = r.state === "err" ? "bad" : r.state === "off" ? "mute" : "ok";
  const text = r.state === "err" ? "not answering" : r.state === "off" ? "switched off" : "answering";
  return h("span", { class: "pill " + kind }, dot(h, r.state === "err" ? "r" : r.state === "off" ? "n" : "g"), text);
}

// showSwitch is the "Show in model picker" switch of one model row: on
// while the model is not hidden. It saves at once - the connection's hide
// list goes out with the rest of the providers, no save bar - and says so
// in a short note; a refused save puts the switch back and shows the
// error. A row of a switched-off connection wears a disabled switch:
// nothing is offered from a connection that is off anyway.
function showSwitch(page, r) {
  if (r.state === "err") return null;
  const { h } = page.ui;
  const box = h("input", { type: "checkbox", class: "switch", checked: !r.hidden,
    disabled: r.state === "off" || undefined, "aria-label": "Show in model picker: " + r.id });
  box.addEventListener("change", async () => {
    const wantShown = box.checked;
    const err = await saveShown(page, r, wantShown);
    if (err) {
      box.checked = !wantShown; // the save was refused: the switch goes back
      page.ui.fail(err);
      return;
    }
    page.ui.say(wantShown ? r.id + " is in the model pickers." : r.id + " is hidden from the model pickers.");
  });
  return box;
}

// saveShown PUTs the providers with one model of r.pname shown or hidden.
// It returns the error, if any; on success save() repaints the page from
// the answer, so the switch needs no other follow-up.
async function saveShown(page, r, shown) {
  const next = page.providers.map(plain);
  const target = next.find((x) => x.name === r.pname);
  if (!target) return new Error("the connection " + r.pname + " is gone");
  const set = new Set(target.hiddenModels || []);
  if (shown) set.delete(r.id);
  else set.add(r.id);
  if (set.size > 0) target.hiddenModels = [...set];
  else delete target.hiddenModels;
  return save(page, next);
}

// reloadOne asks one connection for its list again - the Models tab's own
// reload: no page reload, the button spins and stands disabled while the
// connection answers, and a note says what came back. A model the
// connection gained is shown, like any new one; one it lost wears its
// "no longer offered" row by the hide list. A connection that does not
// answer wears its error in its own group, as the page's first load does.
async function reloadOne(page, name, btn) {
  if (btn) { btn.disabled = true; btn.classList.add("spin"); }
  try {
    const v = await page.ui.api("POST", "/api/providers/" + encodeURIComponent(name) + "/models?view=manage");
    const prev = page.models.find((m) => m.name === name);
    const had = new Set(prev && prev.ok ? prev.models.map((m) => m.id) : []);
    const models = v.models || [];
    const fresh = models.filter((m) => !had.has(m.id)).length;
    page.models = page.models.map((m) => (m.name === name ? { name, ok: true, models } : m));
    page.paint();
    page.ui.say(name + ": " + models.length + " model" + (models.length === 1 ? "" : "s") + (fresh > 0 ? " (" + fresh + " new)" : ""));
  } catch (err) {
    page.models = page.models.map((m) => (m.name === name ? { name, ok: false, err: err.message } : m));
    page.paint();
  } finally {
    if (btn) { btn.disabled = false; btn.classList.remove("spin"); }
  }
}

// sanePrice is the price bound the page shares with the Control Center:
// a finite number of dollars per million tokens, at or above zero and
// below a thousand. A provider answer or a typed number outside it is not
// a price and is never shown as one.
const PRICE = { min: 0, max: 999.99, float: true };
const sanePrice = (n) => typeof n === "number" && isFinite(n) && n >= 0 && n < 1000;

// priceOf is one model's price as the page shows it, first hit wins: the
// person's override on the connection, then the price the provider
// reports, then a connection marked free, then nothing.
function priceOf(p, m) {
  const ov = p.prices && p.prices[m.id];
  if (ov && sanePrice(ov.input) && sanePrice(ov.output)) {
    return { kind: "you", input: ov.input, output: ov.output };
  }
  if (m.price && sanePrice(m.price.input) && sanePrice(m.price.output)) {
    return { kind: "reported", input: m.price.input, output: m.price.output, source: m.priceSource };
  }
  if (p.free) return { kind: "free" };
  return { kind: "none" };
}

// The open price editor, one at a time: the page closes it whenever the
// table repaints, so a save or a reload never leaves it hanging over a
// row that is no longer there.
let openPrice = null;
const closePriceEditor = () => { if (openPrice) openPrice.close(); };

// priceCell is the price column (ADR-0030): what the model costs per
// million tokens and where the price comes from - the person's override,
// a provider's report, a free connection, or no price at all. Clicking it
// opens the editor as a card anchored under the cell: absolutely placed,
// so the row keeps its height, with the two numbers, Save, Cancel, and
// Clear while the price is the person's own. Escape or a click outside
// closes it.
function priceCell(h, page, r) {
  if (r.state === "err" || r.state === "gone") return h("span", { class: "muted" }, "—");
  const { set } = page.ui;
  const cell = r.price;
  const wrap = h("span", { class: "price-cell", title: "Click to set a price" });
  const words = () => {
    if (!cell || cell.kind === "none") return h("span", { class: "muted" }, "no price · token budget only");
    if (cell.kind === "free") return h("span", { class: "muted" }, "free");
    const head = money(cell.input) + " / " + money(cell.output);
    if (cell.kind === "you") return h("span", {}, head, h("span", { class: "muted" }, " · set by you"));
    return h("span", {}, head, h("span", { class: "muted" },
      " · from " + (cell.source === "openrouter" ? "OpenRouter" : "LiteLLM")));
  };
  const paint = () => set(wrap, words());
  let pop = null;
  let off = () => {};
  // place keeps the card under its cell in the page's own coordinates:
  // the table's overflow would clip one anchored inside it, and a card
  // that would not fit below the cell sits above it instead.
  const place = () => {
    if (!pop) return;
    const cr = wrap.getBoundingClientRect();
    const rr = page.root.getBoundingClientRect();
    const ph = pop.getBoundingClientRect().height || 96;
    const below = cr.bottom - rr.top + 4;
    pop.style.left = (cr.left - rr.left) + "px";
    pop.style.top = (below > window.innerHeight - ph ? cr.top - rr.top - ph - 4 : below) + "px";
  };
  const close = () => {
    if (openPrice && openPrice.close === close) openPrice = null;
    off();
    pop = null;
    paint();
  };
  const open = () => {
    closePriceEditor();
    const priced = cell && cell.kind !== "none" && cell.kind !== "free";
    const both = () => { saveBtn.disabled = Boolean(inBox.problem() || outBox.problem()); };
    const inBox = numBox(h, PRICE, priced ? cell.input : "", { class: "price-in",
      "aria-label": "Input price per million tokens for " + r.id }, both);
    const outBox = numBox(h, PRICE, priced ? cell.output : "", { class: "price-out",
      "aria-label": "Output price per million tokens for " + r.id }, both);
    const saveBtn = h("button", { type: "button", class: "button", onclick: (ev) => { ev.stopPropagation(); savePrice(page, r, inBox, outBox); } }, "Save");
    pop = h("span", { class: "price-pop" },
      h("span", { class: "muted small" }, "USD per 1M tokens"),
      h("span", { class: "price-fields" },
        h("label", { class: "price-field" }, h("span", { class: "muted small" }, "In"), inBox.el, inBox.err),
        h("label", { class: "price-field" }, h("span", { class: "muted small" }, "Out"), outBox.el, outBox.err)),
      // The editor's own buttons answer for themselves: a press on them
      // must not bubble to the cell, whose handler would read the closed
      // editor as "nothing open" and open it again.
      h("span", { class: "row tight" },
        saveBtn,
        h("button", { type: "button", class: "button", onclick: (ev) => { ev.stopPropagation(); close(); } }, "Cancel"),
        cell && cell.kind === "you"
          ? h("button", { type: "button", class: "button", onclick: (ev) => { ev.stopPropagation(); clearPrice(page, r); } }, "Clear")
          : null));
    set(wrap, pop);
    place();
    const onDocClick = (ev) => {
      const t = ev && ev.target;
      if (t && t.closest && t.closest(".price-cell")) return;
      close();
    };
    const onKey = (ev) => { if (ev.key === "Escape") close(); };
    const onMove = () => place();
    off = () => {
      document.removeEventListener("click", onDocClick);
      document.removeEventListener("keydown", onKey);
      window.removeEventListener("scroll", onMove);
      window.removeEventListener("resize", onMove);
    };
    document.addEventListener("click", onDocClick);
    document.addEventListener("keydown", onKey);
    window.addEventListener("scroll", onMove);
    window.addEventListener("resize", onMove);
    openPrice = { close };
    inBox.el.focus();
  };
  wrap.addEventListener("click", (ev) => {
    ev.stopPropagation();
    if (pop) return; // already open
    open();
  });
  paint();
  return wrap;
}

// savePrice wears the typed price as the person's override on the model's
// connection, and says so; a number outside the bound is refused here, as
// the Control Center refuses it too.
async function savePrice(page, r, inBox, outBox) {
  if ([inBox.ok(), outBox.ok()].includes(false)) return; // each box says why
  const input = inBox.value();
  const output = outBox.value();
  const next = page.providers.map(plain);
  const target = next.find((x) => x.name === r.pname);
  if (!target) {
    page.ui.fail(new Error("the connection " + r.pname + " is gone"));
    return;
  }
  target.prices = { ...(target.prices || {}), [r.id]: { input, output } };
  const err = await save(page, next);
  if (err) {
    page.ui.fail(err);
    return;
  }
  page.ui.say(r.id + " is priced by you at " + money(input) + " / " + money(output) + " per million tokens.");
}

// clearPrice gives the model's price back to the provider or to free: the
// override goes, and the cell wears whatever the other sources say.
async function clearPrice(page, r) {
  const next = page.providers.map(plain);
  const target = next.find((x) => x.name === r.pname);
  if (!target) {
    page.ui.fail(new Error("the connection " + r.pname + " is gone"));
    return;
  }
  const prices = { ...(target.prices || {}) };
  delete prices[r.id];
  if (Object.keys(prices).length > 0) target.prices = prices;
  else delete target.prices;
  const err = await save(page, next);
  if (err) {
    page.ui.fail(err);
    return;
  }
  page.ui.say(r.id + " is no longer priced by you.");
}

function toggle(ui, on, onChange, label) {
  const { h } = ui;
  const box = h("input", { type: "checkbox", class: "switch", checked: on, "aria-label": label });
  box.addEventListener("change", () => onChange(box.checked));
  return box;
}

// connectionMenuItems is what a connection's group row offers, as the row
// menu wears them: edit the connection, switch it off or on, remove it.
// The words name the connection's whole reach, because the menu sits on
// the group and every model under the group goes with it. These are the
// actions the page already has - the Connections tab's Edit button and
// switch, the dialog's Delete - and nothing invented for the menu; the
// destructive one wears red after the divider the menu draws itself.
function connectionMenuItems(page, index) {
  const p = page.providers[index];
  const flip = () => {
    const next = page.providers.map(plain);
    next[index].disabled = !p.disabled || undefined;
    save(page, next).then((err) => err && page.ui.fail(err));
  };
  return [
    { label: "Edit connection", icon: "pencil", fn: () => editConnection(page, index) },
    { label: "Reload models", icon: "refresh", fn: () => reloadOne(page, p.name) },
    { label: p.disabled ? "Switch on connection" : "Switch off connection", icon: "power", fn: flip },
    { label: "Remove connection", icon: "trash", danger: true, fn: () => removeConnection(page, index) },
  ];
}

function connectionRow(page, p, index) {
  const { h, badge } = page.ui;
  const t = typeOf(p.type);
  return h("div", { class: "list-row" + (p.disabled ? " off" : "") },
    h("div", { class: "list-main" },
      h("div", { class: "mono" }, p.url),
      h("div", { class: "muted small" }, [p.name, t.label, p.private ? "in your network" : null, p.credential ? "key: " + p.credential : "no key",
        p.usedBy.length > 0 ? "used by " + p.usedBy.length + " agent" + (p.usedBy.length > 1 ? "s" : "") : null].filter(Boolean).join(" · "),
      p.url.startsWith("http://") && [" ", badge("unencrypted", "failed", "unencrypted")],
      p.url.startsWith("https://") && [" ", badge("encrypted", "succeeded", "encrypted")]),
      p.disabled && p.usedBy.length > 0 && h("div", { class: "note warn small" },
        "Switched off, but " + p.usedBy.join(", ") + (p.usedBy.length > 1 ? " use" : " uses") + " it: they cannot reach their model until it is on again, or they pick another connection.")),
    h("button", { class: "button", onclick: () => editConnection(page, index) }, "Edit"),
    toggle(page.ui, !p.disabled, (on) => {
      const next = page.providers.map(plain);
      next[index].disabled = !on || undefined;
      save(page, next).then((err) => err && page.ui.fail(err));
    }, (p.disabled ? "Enable " : "Disable ") + p.name));
}

const plain = (p) => {
  const out = { name: p.name, type: p.type, url: p.url };
  if (p.credential) out.credential = p.credential;
  if (p.local) out.local = true;
  if (p.disabled) out.disabled = true;
  if (p.hiddenModels && p.hiddenModels.length > 0) out.hiddenModels = p.hiddenModels;
  // The prices and the free mark round-trip with the connection: a save
  // that only flips a switch must not drop them (ADR-0030).
  if (p.prices && Object.keys(p.prices).length > 0) out.prices = p.prices;
  if (p.free) out.free = true;
  return out;
};

// scheduleNote says what switching a connection did to the schedules on
// the runners: paused when it went off, resumed when it came back on
// (only the ones it paused), and the runners it could not reach.
// Exported for the view test.
export function scheduleNote(sc) {
  if (!sc) return "";
  const n = (k, word) => k + " " + word + (k === 1 ? "" : "s");
  const parts = [];
  if (sc.paused) parts.push("Paused " + n(sc.paused, "schedule") + (sc.paused === 1 ? " that uses" : " that use") + " a switched-off connection.");
  if (sc.resumed) parts.push("Resumed " + n(sc.resumed, "schedule") + " paused when it was switched off.");
  for (const [runner, err] of Object.entries(sc.errors || {})) {
    parts.push("Runner " + runner + " was not changed: " + err);
  }
  return parts.join(" ");
}

// save stores the connections; it returns an error, if any.
async function save(page, next) {
  try {
    const res = await page.ui.api("PUT", "/api/providers", { providers: next });
    const wasOff = new Set(page.providers.filter((p) => p.disabled).map((p) => p.name));
    page.providers = res.providers;
    // A connection that was switched off and is switched on now must be
    // asked for its list: the page never asks one while it is off, so its
    // group would still wear the muted line until its models arrive.
    const woke = res.providers.filter((p) => !p.disabled && wasOff.has(p.name));
    if (woke.length) {
      const lists = await Promise.all(woke.map((p) =>
        page.ui.api("POST", "/api/providers/" + encodeURIComponent(p.name) + "/models?view=manage")
          .then((v) => ({ name: p.name, ok: true, models: v.models || [] }),
            (err) => ({ name: p.name, ok: false, err: err.message }))));
      page.models = page.models.map((m) => lists.find((l) => l.name === m.name) || m);
    }
    // The rows read the connections, so a repaint is all a switch or a
    // save needs; the page refetches its models when it must.
    page.paint();
    const said = scheduleNote(res.schedules);
    if (said) page.ui.say(said);
    return null;
  } catch (err) {
    const errs = (err.data && err.data.errors) || [err.message];
    return new Error(errs.join("; "));
  }
}

function hostPort(url) {
  try {
    const u = new URL(url);
    return { scheme: u.protocol.replace(":", ""), host: u.hostname.toLowerCase(), port: Number(u.port) || (u.protocol === "http:" ? 80 : 443) };
  } catch {
    return null;
  }
}

// keyField is the key box and its eye for one stored state: a stored
// key never travels back to the browser, so the eye - which shows what
// is typed - stays hidden while the box is empty. Exported for the
// view test; editConnection uses it.
export function keyField(h, stored) {
  const placeholder = stored ? "Key stored — it is never shown again. Type a new one to replace it." : "the key";
  const key = h("input", { autocomplete: "new-password", placeholder });
  key.type = "password"; // a property, not an attribute: the eye switches it
  // type="button": the row lives in a dialog form; a default submit
  // button would close it on the first click.
  const eye = h("button", { type: "button", class: "icon-button", title: "Show the key", "aria-label": "Show the key",
    onclick: () => {
      const shown = key.type === "password";
      key.type = shown ? "text" : "password";
      eye.title = shown ? "Hide the key" : "Show the key";
      eye.setAttribute("aria-label", eye.title);
      icon.className = "icon " + (shown ? "icon-eye-off" : "icon-eye");
    } }, h("span", { class: "icon icon-eye" }));
  const icon = eye.childNodes[0]; // the button's icon: a browser exposes it as firstChild, the stub as a list
  const sync = () => { eye.hidden = key.value === ""; };
  key.addEventListener("input", sync);
  sync();
  return { key, eye, sync };
}

function editConnection(page, index) {
  const { h, set, api, say } = page.ui;
  const dialog = document.getElementById("dialog");
  const existing = index >= 0 ? page.providers[index] : null;
  const cred = existing && page.credentials.find((c) => c.name === existing.credential);
  const type = h("select", {}, TYPES.map((t) => h("option", { value: t.id }, t.label)));
  const url = h("input", { required: true, inputmode: "url", autocomplete: "off", spellcheck: "false" });
  const enabled = toggle(page.ui, !existing || !existing.disabled, () => {}, "Enabled");
  // The verify line wears no space until there is something in it: an
  // empty grid item would open a hole between the declaration and Auth.
  const verifyOut = h("div", { class: "small", hidden: true });
  const auth = h("select", {}, Object.entries(AUTH).map(([k, a]) => h("option", { value: k }, a.label)));
  const { key, eye } = keyField(h, !!cred);
  const customHeader = h("input", { autocomplete: "off", placeholder: "X-My-Key", pattern: "[A-Za-z0-9\\-]{1,64}" });
  const name = h("input", { required: true, pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?", autocomplete: "off" });
  const local = h("input", { type: "checkbox" });
  const free = h("input", { type: "checkbox" });
  // The declaration sits by the URL it describes, not under "Advanced": a
  // newcomer typing http://mac-studio.fritz.box meets it where the clear
  // text is typed. The hint asks the question only while the answer is
  // missing: an http URL and the box unticked.
  const checks = [liveText(h, url, (v) => urlProblem(v)), liveText(h, name, nameProblem),
    liveText(h, customHeader, headerProblem, { when: () => auth.value === "custom" })];
  const localHint = h("p", { class: "muted note", hidden: true },
    "Is this machine in your own network? Tick 'Runs in my own network' below.");
  const syncLocalHint = () => {
    localHint.hidden = !(url.value.trim().toLowerCase().startsWith("http://") && !local.checked);
  };
  url.addEventListener("input", syncLocalHint);
  local.addEventListener("change", syncLocalHint);
  const problem = h("div", {});
  const keyRow = h("div", { class: "row tight auth" }, auth, key, eye);
  // The note about the key goes with the key field: with Auth on None
  // there is no key to keep, and a note about a secret that does not
  // exist is noise.
  const keyNote = h("span", { class: "muted note" }, "The key is kept as a secret and sent only to this address; agents never see it.");
  // The hide list round-trips through the dialog as it is: the Models
  // list's switches own it now, and saving a connection keeps the
  // person's choices.
  const hidden = new Set(existing && existing.hiddenModels || []);
  const sync = () => {
    key.hidden = auth.value === "none";
    keyNote.hidden = auth.value === "none";
    // The eye only appears once there is something to show: a stored
    // key never travels back to the browser, so while the box is empty
    // the button would do nothing.
    if (key.hidden || key.value === "") eye.hidden = true;
    customHeader.closest && (customHeader.parentElement && (customHeader.parentElement.hidden = auth.value !== "custom"));
    syncLocalHint();
  };
  auth.addEventListener("change", sync);
  type.addEventListener("change", () => {
    const t = typeOf(type.value);
    url.placeholder = t.placeholder;
    if (!existing) {
      url.value = t.url;
      auth.value = t.auth;
      local.checked = t.local;
      if (!name.value || TYPES.some((x) => x.id === name.value)) name.value = t.id;
    }
    sync();
  });
  // The connection as typed, for checking and saving.
  const current = () => {
    const a = AUTH[auth.value];
    return {
      provider: {
        name: name.value.trim() || "test", type: type.value, url: url.value.trim().replace(/\/+$/, ""),
        local: local.checked, free: free.checked || undefined,
      },
      header: auth.value === "custom" ? customHeader.value.trim() : a.header,
      prefix: a.prefix,
    };
  };
  const verify = async () => {
    verifyOut.hidden = false;
    set(verifyOut, h("span", { class: "muted" }, "Checking…"));
    const c = current();
    const body = { ...c.provider };
    if (auth.value !== "none" && key.value !== "") body.auth = { header: c.header, prefix: c.prefix, key: key.value };
    else if (auth.value !== "none" && existing && existing.credential) body.credential = existing.credential;
    try {
      const r = await api("POST", "/api/providers/test", body);
      set(verifyOut, h("span", { class: "ok-text" }, "✓ Connected: " + r.models.length + " model" + (r.models.length === 1 ? "" : "s") +
        (r.models.length > 0 ? " (" + r.models.slice(0, 4).map((m) => m.id).join(", ") + (r.models.length > 4 ? ", …" : "") + ")" : "")));
    } catch (err) {
      set(verifyOut, h("span", { class: "error-text" }, "✗ " + err.message));
    }
  };
  if (existing) {
    type.value = existing.type;
    url.value = existing.url;
    name.value = existing.name;
    name.disabled = true;
    local.checked = !!existing.local;
    free.checked = !!existing.free;
    auth.value = existing.credential ? authOf(cred) : "none";
    if (cred && auth.value === "custom") customHeader.value = cred.header;
    url.placeholder = typeOf(existing.type).placeholder;
  } else {
    type.value = "anthropic";
    type.dispatchEvent(new Event("change"));
  }
  const form = h("form", { method: "dialog", onsubmit: async (ev) => {
    ev.preventDefault();
    set(problem);
    if (!allOk(checks)) return; // each field says why
    const c = current();
    const next = page.providers.map(plain);
    const p = { ...c.provider, credential: undefined, disabled: !enabled.checked || undefined };
    // The hide list round-trips as it is: the Models list's switches own
    // it, so saving a connection keeps the person's choices. The prices
    // do the same (ADR-0030): the price column owns them, not this dialog.
    p.hiddenModels = hidden.size > 0 ? [...hidden] : undefined;
    p.prices = existing && existing.prices ? existing.prices : undefined;
    // The key: kept as a secret that goes only to this address.
    if (auth.value !== "none") {
      const hp = hostPort(p.url);
      const credName = (existing && existing.credential) || p.name;
      const needsKey = !cred || key.value !== "";
      if (needsKey && key.value === "") {
        set(problem, h("div", { class: "error-box" }, "Enter the key, or choose None."));
        return;
      }
      if (!hp || !c.header) {
        set(problem, h("div", { class: "error-box" }, "Check the address and the header."));
        return;
      }
      const body = { hosts: [hp.host], scheme: hp.scheme, port: hp.port, header: c.header, prefix: c.prefix };
      if (key.value !== "") body.secret = key.value;
      try {
        await api("PUT", "/api/credentials/" + encodeURIComponent(credName), body);
      } catch (err) {
        set(problem, h("div", { class: "error-box" }, err.message));
        return;
      } finally {
        key.value = "";
      }
      p.credential = credName;
    }
    if (existing) next[index] = plain(p);
    else next.push(plain(p));
    const err = await save(page, next);
    if (err) {
      set(problem, h("div", { class: "error-box" }, err.message));
      return;
    }
    dialog.close();
    say("Saved the connection " + p.name + ".");
    page.reload();
  } },
  h("div", { class: "card-head" }, h("h1", {}, existing ? "Edit connection" : "Add connection"),
    h("button", { type: "button", class: "icon-button", title: "Close", "aria-label": "Close", onclick: () => dialog.close() }, "✕")),
  h("div", { class: "form-stack" },
    h("label", {}, "Connection type", type),
    h("label", {}, "URL", h("div", { class: "row tight" }, url,
      h("button", { type: "button", class: "icon-button", title: "Check the connection", "aria-label": "Check the connection", onclick: verify }, "⟳"), enabled)),
    localHint,
    // The words and the note share one flex item, so the title keeps
    // its line and the note sits under it at the dialog's full width.
    h("label", { class: "check" }, local,
      h("span", {}, "Runs in my own network",
        h("span", { class: "muted note" },
          "Only changes how the risk is rated. The agent can still reach only the hosts you allowed."))),
    h("label", { class: "check" }, free,
      h("span", {}, "Free - runs on my own hardware",
        h("span", { class: "muted note" },
          "Its models cost nothing: the price column says free, and a budget counts them as zero."))),
    verifyOut,
    h("label", {}, "Auth", keyRow),
    keyNote,
    h("details", { open: !existing }, h("summary", {}, "Advanced"),
      h("div", { class: "form-stack" },
        h("label", {}, "Name", name, h("span", { class: "muted note" }, "How agents refer to this connection.")),
        h("label", { hidden: true }, "Header", customHeader)))),
  problem,
  h("div", { class: "actions spread" },
    existing ? h("button", { type: "button", class: "danger", onclick: () => removeConnection(page, index) }, "Delete") : h("span", {}),
    h("button", { class: "primary" }, "Save")));
  set(dialog, form);
  sync();
  dialog.showModal();
}

async function removeConnection(page, index) {
  const { say, fail } = page.ui;
  const p = page.providers[index];
  if (!(await ask("Delete the connection " + p.name + "?" + (p.usedBy.length > 0 ? " The agents that use it (" + p.usedBy.join(", ") + ") keep working: they have their own copy of the model." : "")))) return;
  const err = await save(page, page.providers.filter((_, i) => i !== index).map(plain));
  if (err) {
    fail(err);
    return;
  }
  document.getElementById("dialog").close();
  say("Deleted " + p.name + ". Its key stays under Secrets & variables.");
}
