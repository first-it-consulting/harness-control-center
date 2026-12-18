// mcp-servers.js: the MCP server catalogue - the servers agents name.
//
// An agent names a server by name (spec.mcp.servers); the Control Center
// resolves the name into the entry when the agent starts, so a runner only
// ever sees inline definitions. This page is where the catalogue is kept:
// the list with what each server is and the risk it adds, the three ways
// to add one (a form, a pasted mcpServers block, an installed plugin), and
// one server's page - what it is, its settings, the tools a probe learned
// about it, and who names it.
//
// A secret never belongs here: an entry's env holds a reference
// ({secret: NAME}) or a plain non-secret value, and the literals a paste
// carries go to the store write-only - the import moves them, and its
// preview says which names they become, never their values.

import { ask } from "./ask.js";
import { card, listTable, pageHead, pageMeta, pill, rowMenu, saveBar, tabs } from "./components.js";
import { fmtWhen } from "./format.js";
import { dialogForm, passwordBox } from "./credentials.js";

const LEAD = "The MCP servers your agents can use. An agent names one here by name; the Control Center resolves it into the agent when it starts. A secret is a reference to the store, never written in an entry.";

// The name's shape, as the server's syntax has it (internal/spec):
// 1-63 lowercase letters, digits or '-', starting and ending with a
// letter or digit. The form answers it as it is typed.
const NAME_RE = /^[a-z0-9]([a-z0-9\-]{0,61}[a-z0-9])?$/;

// PIN_MSG is what the package field says when it carries no pinned
// version: the form asks for the pin the rating wants, in the example's
// own words.
const PIN_MSG = "Add a version, e.g. @modelcontextprotocol/server-github@2025.4.8";
const PIN_NPX = /@(\d+\.\d+\.\d+)$/;
const PIN_UVX = /==(\d+\.\d+\.\d+)$/;

// RISK_ORDER is the four tiers in order, for the Risk column's sort.
const RISK_ORDER = { safe: 0, low: 1, medium: 2, high: 3 };

// kindOf says what a server entry is, from the entry itself: a URL is a
// remote server, a plugin names an installed plugin, an npx/uvx command
// launches a package, any other command runs a program. The validator
// refuses an entry that defines nothing, so the last line never shows.
export function kindOf(srv) {
  if (srv.url) return "Remote";
  if (srv.plugin) return "Plugin";
  if (srv.command === "npx" || srv.command === "uvx") return "Package";
  if (srv.command) return "Local";
  return "Unknown";
}

// isSSE says whether the server speaks SSE: the transport the relay
// cannot filter, so it carries no tool list and cannot be probed.
const isSSE = (srv) => srv.type === "sse";

// hostOf is a remote server's host name, for the sentences that name it.
function hostOf(url) {
  try {
    return new URL(url).hostname;
  } catch {
    return url;
  }
}

// ENTRY_KEYS are the entry's own keys, in the order the file writes them.
// The view's other keys (usedBy, risk, toolsCache) are the catalogue's
// notes about the entry, never part of it.
const ENTRY_KEYS = ["url", "plugin", "type", "command", "args", "env", "cwd", "run", "egress", "credential", "tools", "sandbox"];

// entryOf keeps an entry's own keys out of a view, so a form built over a
// saved entry carries the definition and nothing else.
function entryOf(base) {
  const out = {};
  for (const k of ENTRY_KEYS) {
    if (base && base[k] !== undefined && base[k] !== null && !(Array.isArray(base[k]) && base[k].length === 0)) out[k] = base[k];
  }
  return out;
}

// yamlScalar writes one value as YAML: numbers and booleans plain,
// strings quoted whenever the plain form would read as something else or
// break the line. Double quotes are valid YAML and JSON escapes are the
// ones YAML understands too. The reserved first characters (@ and `) and
// a date shape are quoted as well: a plain scalar may not start with
// either, and a date would read as something other than the words.
function yamlScalar(v) {
  if (v === null || v === undefined) return "null";
  if (typeof v === "number" || typeof v === "boolean") return String(v);
  const s = String(v);
  if (s === "" || /^[-?:,[\]{}#&*!|>%`'"@]/.test(s) || /:\s|\s#|^\s|\s$|:$|\n|\t/.test(s)
    || /^(true|false|null|yes|no|on|off|~)$/i.test(s) || /^\d{4}-\d{2}-\d{2}/.test(s)
    || !Number.isNaN(Number(s))) {
    return JSON.stringify(s);
  }
  return s;
}

// yamlValue writes one value under its key: a scalar inline, a list or a
// mapping on the lines below. indent is where the value's own keys sit -
// two spaces under the key that introduced it, as the file writes them.
function yamlValue(v, indent) {
  if (Array.isArray(v)) {
    return ":\n" + v.map((x) => indent + "- " + yamlScalar(x)).join("\n");
  }
  if (v && typeof v === "object") {
    return ":\n" + Object.keys(v).map((k) => indent + k + yamlValue(v[k], indent + "  ")).join("\n");
  }
  return ": " + yamlScalar(v);
}

// entryYAML is one entry as the catalogue file writes it: the keys in the
// file's order, empties left out, and the name left out - the address
// names it, and a second copy of it could only disagree.
export function entryYAML(srv) {
  const lines = [];
  for (const k of ENTRY_KEYS) {
    const v = srv[k];
    if (v === undefined || v === null || v === "" || (Array.isArray(v) && v.length === 0)) continue;
    lines.push(k + yamlValue(v, "  "));
  }
  return lines.join("\n") + "\n";
}

const errBox = (h, msg) => h("div", { class: "error-box" }, msg);
const note = (h, t) => h("span", { class: "muted note" }, t);

// --- the form ---

// serverForm is the entry's fields: the name, the kind, and the fields
// the kind wears. read() builds the entry over the base (the saved one
// when editing, so the fields the form does not wear - env, egress,
// tools, sandbox - ride along unchanged), or answers with the reason it
// cannot. onDirty hears every keystroke, for the save bar.
function serverForm(ui, base, opts) {
  const { h } = ui;
  const o = opts || {};
  const editing = Boolean(o.editing);
  const dirty = () => { if (o.onDirty) o.onDirty(); };
  const name = h("input", { required: true, pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?", autocomplete: "off", value: (base && base.name) || "" });
  if (editing) name.disabled = true;
  const kind = h("select", { "aria-label": "Kind", onchange: sync },
    h("option", { value: "http" }, "Remote (http)"),
    h("option", { value: "sse" }, "Remote (sse)"),
    h("option", { value: "package" }, "Package (npx or uvx)"),
    h("option", { value: "command" }, "Command (stdio)"),
    h("option", { value: "plugin" }, "Plugin"));
  const url = h("input", { type: "url", placeholder: "https://api.github.com/mcp", autocomplete: "off", oninput: dirty });
  const credential = h("input", { autocomplete: "off", placeholder: "github", oninput: dirty });
  const launcher = h("select", { "aria-label": "Launcher", onchange: dirty },
    h("option", { value: "npx" }, "npx (npm)"), h("option", { value: "uvx" }, "uvx (PyPI)"));
  const pkg = h("input", { autocomplete: "off", placeholder: "@modelcontextprotocol/server-github@2025.4.8", oninput: dirty });
  const extraArgs = h("input", { autocomplete: "off", placeholder: "more arguments, separated by commas", oninput: dirty });
  const command = h("input", { autocomplete: "off", placeholder: "node", oninput: dirty });
  const cmdArgs = h("input", { autocomplete: "off", placeholder: "server.js, --port, 8080", oninput: dirty });
  const plugin = h("input", { autocomplete: "off", placeholder: "github-plugin", oninput: dirty });
  const remoteBox = h("div", { class: "form-stack nested" },
    h("label", {}, "URL", url),
    h("label", {}, "Credential", credential, note(h, "The credential the runner's broker adds for its host, by name. The agent never sees it.")),
    note(h, "A harness that uses this server must allow its host in its permissions.network.egress; the policy enforces it."));
  const packageBox = h("div", { class: "form-stack nested" },
    h("div", { class: "row" }, h("label", {}, "Launcher", launcher), h("label", {}, "Package", pkg)),
    h("label", {}, "More arguments", extraArgs, note(h, "Flags and arguments that come with the package, separated by commas.")));
  const commandBox = h("div", { class: "form-stack nested" },
    h("label", {}, "Command", command),
    h("label", {}, "Arguments", cmdArgs, note(h, "Separated by commas.")));
  const pluginBox = h("div", { class: "form-stack nested" },
    h("label", {}, "Plugin", plugin, note(h, "An installed mcp-server plugin, by name. It runs in a sandbox of its own, with the plugin's own permissions.")));
  const boxes = { remote: remoteBox, package: packageBox, command: commandBox, plugin: pluginBox };
  function sync() {
    const k = kind.value;
    remoteBox.hidden = !(k === "http" || k === "sse");
    packageBox.hidden = k !== "package";
    commandBox.hidden = k !== "command";
    pluginBox.hidden = k !== "plugin";
  }
  // Prefill from the base entry.
  if (base) {
    const k = base.plugin ? "plugin"
      : base.url ? (base.type === "sse" ? "sse" : "http")
        : base.command === "npx" || base.command === "uvx" ? "package"
          : base.command ? "command" : "http";
    kind.value = k;
    if (base.url) url.value = base.url;
    if (base.credential) credential.value = base.credential;
    if (k === "package") {
      launcher.value = base.command;
      const args = base.args || [];
      const at = args.findIndex((a) => !a.startsWith("-"));
      pkg.value = at >= 0 ? args[at] : "";
      const rest = args.filter((_, i) => i !== at);
      extraArgs.value = rest.join(", ");
    }
    if (k === "command") {
      command.value = base.command;
      cmdArgs.value = (base.args || []).join(", ");
    }
    if (base.plugin) plugin.value = base.plugin;
  }
  sync();
  const splitArgs = (s) => s.split(",").map((x) => x.trim()).filter(Boolean);
  const read = () => {
    const n = name.value.trim();
    if (!n) return { error: "Give the server a name." };
    if (!NAME_RE.test(n)) return { error: "Names are 1-63 lowercase letters, digits or '-', starting and ending with a letter or digit." };
    const k = kind.value;
    const entry = entryOf(base);
    delete entry.url; delete entry.plugin; delete entry.command; delete entry.args; delete entry.type; delete entry.credential;
    entry.name = n;
    if (k === "http" || k === "sse") {
      const u = url.value.trim();
      if (!u) return { error: "Give the server its URL." };
      entry.type = k;
      entry.url = u;
      const c = credential.value.trim();
      if (c) entry.credential = c;
    } else if (k === "package") {
      const p = pkg.value.trim();
      if (!p) return { error: PIN_MSG };
      const pin = launcher.value === "npx" ? PIN_NPX.test(p) : PIN_UVX.test(p);
      if (!pin) return { error: PIN_MSG };
      entry.command = launcher.value;
      const rest = splitArgs(extraArgs.value);
      entry.args = rest.length > 0 ? [p, ...rest] : [p];
    } else if (k === "command") {
      const c = command.value.trim();
      if (!c) return { error: "Give the server its command." };
      entry.command = c;
      const a = splitArgs(cmdArgs.value);
      if (a.length > 0) entry.args = a;
    } else {
      const p = plugin.value.trim();
      if (!p) return { error: "Name the plugin this server runs." };
      entry.plugin = p;
    }
    return { entry };
  };
  const el = h("div", { class: "form-stack" },
    h("label", {}, "Name", name, editing ? note(h, "The name is the address; to rename a server, add a new one and remove this.") : null),
    h("label", {}, "Kind", kind),
    remoteBox, packageBox, commandBox, pluginBox);
  return { el, read };
}

// --- the list ---

// mcpServersView is the catalogue's list: every entry with what it is,
// where it runs, the risk it adds, the tools a probe learned about it and
// who names it.
export async function mcpServersView(ui) {
  const { h, api, show } = ui;
  const page = { ui, servers: [], runners: [] };

  const head = h("div", { class: "head head-side" },
    h("div", {}, h("h1", {}, "MCP servers"), h("p", { class: "muted" }, LEAD)),
    h("button", { class: "primary", type: "button", onclick: () => addDialog(page) }, "+ Add MCP server"));

  const table = listTable(h, {
    searchPlaceholder: "Search servers…",
    columns: [
      {
        key: "name", label: "Name", sortable: true, sortValue: (r) => r.name,
        // The search walks the row's text: the name, and - folded out of
        // sight - the tools a probe learned about it, so a person can find
        // the server that carries the tool they remember.
        render: (r) => [h("b", {}, r.name), h("span", { class: "sr-only" }, searchText(r))],
      },
      { key: "kind", label: "Kind", sortable: true, render: (r) => kindOf(r) },
      { key: "where", label: "Where it runs", render: (r) => (kindOf(r) === "Remote"
        ? h("span", { class: "mono" }, hostOf(r.url))
        : h("span", { class: "muted" }, "its own sandbox")) },
      {
        key: "risk", label: "Risk", sortable: true, sortValue: (r) => (RISK_ORDER[r.risk] === undefined ? 9 : RISK_ORDER[r.risk]),
        render: (r) => (kindOf(r) === "Plugin"
          // A plugin's risk is the plugin's own, rated where plugins are
          // rated: the entry adds nothing, and "safe" would be a lie by
          // omission. The pill says whose risk it is.
          ? h("span", { title: "the risk is the plugin's own: " + r.plugin }, pill(h, "as plugin", "info"))
          : h("span", { class: "risk " + r.risk, title: (r.riskWhy || []).join("; ") }, r.risk)),
      },
      {
        key: "tools", label: "Tools",
        render: (r) => (r.toolsCache ? String(r.toolsCache.tools.length) : h("span", { class: "muted" }, "—")),
      },
      {
        key: "used", label: "Used by",
        render: (r) => ((r.usedBy || []).length > 0
          ? r.usedBy.length + (r.usedBy.length === 1 ? " agent" : " agents")
          : h("span", { class: "muted" }, "—")),
      },
      { key: "menu", label: "", cls: "cell-act", render: (r) => rowMenu(h, r.name, menuItems(page, r)) },
    ],
    filters: [
      {
        id: "kind", label: "Kind:", value: "all",
        options: ["all", "Remote", "Package", "Local", "Plugin"].map((k) => ({ id: k, label: k })),
        match: (r, v) => v === "all" || kindOf(r) === v,
      },
      {
        id: "risk", label: "Risk:", value: "all",
        options: ["all", "safe", "low", "medium", "high"].map((k) => ({ id: k, label: k })),
        match: (r, v) => v === "all" || r.risk === v,
      },
      {
        // The runner filter answers "what can I use on this runner": a
        // plugin server only where the plugin is installed, the rest
        // anywhere (they run in a sandbox of their own, or are remote).
        id: "runner", label: "Runner:", value: "",
        options: [{ id: "", label: "all" }],
        match: (r, v) => !v || canRunOn(page, r, v),
      },
    ],
    rows: [],
    onRow: (r) => { location.hash = "#/mcp-server/" + encodeURIComponent(r.name); },
    empty: "No MCP servers yet.",
  });

  show(h("section", { class: "mcp-root" }, head, table.el));

  function paint() {
    table.setRows(page.servers);
    table.setOptions("runner", [{ id: "", label: "all" }, ...page.runners.map((r) => ({ id: r.name, label: r.name }))]);
  }

  page.reload = async () => {
    let list;
    try {
      list = await api("GET", "/api/mcp-servers");
    } catch (err) {
      // The catalogue itself cannot be read: the card says so - the file's
      // path and the parser's sentence ride in the message - and the
      // writes stay refused until the file is whole again.
      show(h("section", { class: "mcp-root" }, head,
        card(h, "The catalogue cannot be read", errBox(h, err.message))));
      return;
    }
    let runners = [];
    try {
      runners = await api("GET", "/api/runners");
    } catch {
      runners = []; // the filter narrows to what is known; nothing breaks
    }
    page.servers = (list && list.servers) || [];
    page.runners = Array.isArray(runners) ? runners : [];
    paint();
  };
  await page.reload();
}

// searchText is what the row folds out of sight for the search: the tools
// a probe learned about it, names and descriptions.
function searchText(r) {
  const c = r.toolsCache;
  if (!c || !c.tools) return "";
  return " " + c.tools.map((t) => t.name + " " + (t.description || "")).join(" ");
}

// canRunOn says whether a server can run on a runner: a plugin server
// only where its plugin is installed, the rest anywhere.
function canRunOn(page, r, runnerName) {
  if (kindOf(r) !== "Plugin") return true;
  const runner = page.runners.find((x) => x.name === runnerName);
  return ((runner && runner.plugins) || []).some((p) => p.type === "mcp-server" && p.name === r.plugin);
}

// menuItems is what a row's dots offer: edit it, test it, remove it. The
// row itself opens the page, so the menu does not repeat that. An SSE
// server carries no Test: the transport cannot be probed, and the Tools
// tab says so.
function menuItems(page, r) {
  const items = [
    { label: "Edit", icon: "pencil", fn: () => { location.hash = "#/mcp-server/" + encodeURIComponent(r.name) + "/settings"; } },
  ];
  if (!isSSE(r)) {
    items.push({ label: "Test", icon: "play", fn: () => testDialog(page, r) });
  }
  items.push({ label: "Remove", icon: "trash", danger: true, fn: () => removeServer(page, r) });
  return items;
}

// removeServer asks before it removes, and the question names the agents
// that would turn invalid: the server's own refusal (409) is the CLI's
// safety net; here the confirmation is the person knowing, so the delete
// says force.
async function removeServer(page, r) {
  const { api, say, fail } = page.ui;
  const used = r.usedBy || [];
  const q = "Remove the MCP server " + r.name + "?" + (used.length > 0
    ? " These agents name it: " + used.join(", ") + ". They turn invalid until they pick another server."
    : "") + " Its cached tools go with it.";
  if (!(await ask(q))) return;
  try {
    await api("DELETE", "/api/mcp-servers/" + encodeURIComponent(r.name) + "?force=1");
    say("Removed " + r.name + ".");
    page.reload();
  } catch (err) {
    fail(err);
  }
}

// testDialog tests one server on one runner, through the same dialog the
// secret copies wear for sudo's password: a first attempt without one,
// the box when the runner answers 403 needPassword, and the retry with
// the password in the body. With no runner named and more than one to
// choose from, the dialog carries the choice.
function testDialog(page, srv, runnerName) {
  const { ui } = page;
  const { h, api, say } = ui;
  if (page.runners.length === 0) {
    say("Add a runner first: the probe runs only on a runner, in its own sandbox.");
    return;
  }
  // The box wears the runner-agnostic words: the runner may be chosen in
  // the dialog below, after the box was made.
  const pw = passwordBox(ui);
  let sel = null;
  const fields = [];
  if (!runnerName && page.runners.length > 1) {
    sel = h("select", { "aria-label": "Runner" }, page.runners.map((r) => h("option", { value: r.name }, r.name)));
    fields.push(h("label", {}, "Runner", sel));
  }
  fields.push(h("p", {}, "The runner starts the server in its own sandbox, asks for its tools and stops it again. What it answers is cached in the catalogue."), pw.box);
  dialogForm(ui, "Test " + srv.name + "?", fields, async () => {
    const on = sel ? sel.value : (runnerName || page.runners[0].name);
    const body = {};
    const p = pw.take();
    if (p !== undefined) body.sudoPassword = p;
    try {
      await api("POST", "/api/mcp-servers/" + encodeURIComponent(srv.name) + "/test?runner=" + encodeURIComponent(on),
        Object.keys(body).length > 0 ? body : undefined);
    } catch (err) {
      if (err.data && err.data.needPassword) {
        pw.ask(err.message);
        return false;
      }
      throw err;
    }
    say("Tested " + srv.name + " on " + on + ".");
    page.reload();
  }, "Test");
}

// --- the add dialog ---

// addDialog is the three ways to add a server: a form per transport, a
// pasted mcpServers block (previewed before anything is stored), and an
// installed plugin. Uploading a plugin from the browser is phase 2; the
// note says the command that does it meanwhile.
function addDialog(page) {
  const { ui } = page;
  const { h, api, set, say } = ui;
  const dialog = document.getElementById("dialog");
  const problem = h("div", {});
  const ways = [
    { id: "form", label: "Form" },
    { id: "paste", label: "Paste config" },
    { id: "plugin", label: "Install plugin" },
  ];
  let way = "form";
  let pluginLoaded = false;
  const segRow = h("div", { class: "segmented" });
  const panelBox = h("div", {});

  const paintSeg = () => set(segRow, ways.map((w) => h("button", {
    type: "button", class: w.id === way ? "active" : "", "aria-pressed": String(w.id === way),
    onclick: () => { way = w.id; paintSeg(); paintPanel(); },
  }, w.label)));

  function paintPanel() {
    set(problem);
    if (way === "form") set(panelBox, formPanel());
    else if (way === "paste") set(panelBox, pastePanel());
    else set(panelBox, pluginPanel());
  }

  // The form way: the fields by transport, and the entry they read to.
  function formPanel() {
    const form = serverForm(ui, null, {});
    const submit = h("button", { class: "primary", type: "button", onclick: () => submitForm(form) }, "Add server");
    return h("div", { class: "form-stack" }, form.el, problem,
      h("div", { class: "actions" }, submit, h("button", { type: "button", onclick: () => dialog.close() }, "Cancel")));
  }
  async function submitForm(form) {
    set(problem);
    const r = form.read();
    if (r.error) { set(problem, errBox(h, r.error)); return; }
    if (page.servers.some((s) => s.name === r.entry.name)) {
      set(problem, errBox(h, "the catalogue already holds " + r.entry.name + "."));
      return;
    }
    try {
      await api("PUT", "/api/mcp-servers/" + encodeURIComponent(r.entry.name), { yaml: entryYAML(r.entry) });
      dialog.close();
      say("Added " + r.entry.name + ".");
      page.reload();
    } catch (err) {
      set(problem, errBox(h, err.message));
    }
  }

  // The paste way: an mcpServers block, previewed with what it means -
  // the servers, the secrets the literals would become (names, never
  // values), the credentials, and the import's notes - before anything is
  // stored.
  function pastePanel() {
    const ta = h("textarea", {
      rows: "8", spellcheck: "false", class: "yaml",
      placeholder: '{"mcpServers": {"github": {"url": "https://api.github.com/mcp"}}}',
      "aria-label": "mcpServers block (JSON)",
    });
    const preview = h("div", {});
    let last = null;
    const doPreview = async () => {
      set(problem);
      set(preview);
      last = null;
      try {
        last = await api("POST", "/api/mcp-servers/import", { json: ta.value });
        const servers = last.servers || [];
        set(preview,
          h("div", { class: "card" }, h("h3", { class: "card-title" }, "What the block means"),
            servers.map((s) => h("div", { class: "list-row" },
              h("div", { class: "list-main" }, h("strong", {}, s.name),
                h("div", { class: "muted small" }, kindOf(s) + " · risk " + s.risk)))),
            (last.secrets || []).length > 0
              ? h("p", {}, "Stored write-only as secrets: ", h("span", { class: "mono" }, last.secrets.join(", ")), ". Their values go to the store and are never shown again.")
              : null,
            (last.credentials || []).length > 0
              ? h("p", {}, "Stored as credentials: ", h("span", { class: "mono" }, last.credentials.join(", ")), ".")
              : null,
            (last.notes || []).length > 0 ? h("ul", { class: "explain" }, last.notes.map((x) => h("li", {}, x))) : null,
            servers.length > 0
              ? h("div", { class: "actions" }, h("button", { class: "primary", type: "button", onclick: () => doImport(ta) }, "Add " + servers.length + " server" + (servers.length === 1 ? "" : "s")))
              : h("p", { class: "muted" }, "The block carries no servers.")));
      } catch (err) {
        set(problem, errBox(h, err.message));
      }
    };
    const doImport = async (area) => {
      set(problem);
      try {
        const r = await api("POST", "/api/mcp-servers/import", { json: area.value, confirm: true });
        dialog.close();
        say("Added " + ((r.servers || []).length) + " server" + ((r.servers || []).length === 1 ? "" : "s") + ".");
        page.reload();
      } catch (err) {
        set(problem, errBox(h, err.message));
      }
    };
    return h("div", { class: "form-stack" },
      h("label", {}, "An mcpServers block, as a client writes it (JSON)", ta),
      note(h, "A literal token in the block is moved to the store write-only, and the entry keeps a reference to it. The preview names what becomes of each; it never shows a value."),
      h("div", { class: "row tight" }, h("button", { type: "button", onclick: doPreview }, "Preview"), problem),
      preview,
      h("div", { class: "actions" }, h("button", { type: "button", onclick: () => dialog.close() }, "Cancel")));
  }

  // The plugin way: the mcp-server plugins the runners already hold, each
  // with the button that adds a catalogue entry naming it.
  function pluginPanel() {
    const listBox = h("div", {});
    set(listBox, h("p", { class: "muted" }, "Asking the runners…"));
    const loadPlugins = async () => {
      let runners = [];
      try {
        runners = await api("GET", "/api/runners");
      } catch {
        runners = [];
      }
      const rows = [];
      for (const r of Array.isArray(runners) ? runners : []) {
        for (const p of r.plugins || []) {
          if (p.type !== "mcp-server") continue;
          rows.push(h("div", { class: "list-row" },
            h("div", { class: "list-main" }, h("strong", {}, p.name),
              h("div", { class: "muted small" }, "on " + r.name + (p.version ? ", " + p.version : ""))),
            h("button", { class: "button", type: "button", onclick: () => addPluginEntry(p.name) }, "Add")));
        }
      }
      set(listBox, rows.length > 0
        ? h("div", { class: "card" }, h("div", { class: "list" }, ...rows))
        : h("p", { class: "muted" }, "No runner has an mcp-server plugin yet."));
    };
    // The panel asks the runners when it opens, once: the plugins change
    // rarely, and a re-ask on every switch would flash the list.
    if (!pluginLoaded) { pluginLoaded = true; loadPlugins(); }
    const addPluginEntry = async (pname) => {
      set(problem);
      if (page.servers.some((s) => s.name === pname)) {
        set(problem, errBox(h, "the catalogue already holds " + pname + "."));
        return;
      }
      try {
        await api("PUT", "/api/mcp-servers/" + encodeURIComponent(pname), { yaml: entryYAML({ name: pname, plugin: pname }) });
        dialog.close();
        say("Added " + pname + ".");
        page.reload();
      } catch (err) {
        set(problem, errBox(h, err.message));
      }
    };
    return h("div", { class: "form-stack" },
      listBox, problem,
      h("p", { class: "muted note" },
        "Uploading a plugin from the browser comes in phase 2. Meanwhile, install one with ",
        h("code", {}, "hcc plugin install"),
        " on its runner."),
      h("div", { class: "actions" }, h("button", { type: "button", onclick: () => dialog.close() }, "Cancel")));
  }

  const form = h("form", { method: "dialog", onsubmit: (ev) => ev.preventDefault() },
    h("div", { class: "card-head" }, h("h1", {}, "Add MCP server"),
      h("button", { type: "button", class: "icon-button", title: "Close", "aria-label": "Close", onclick: () => dialog.close() }, "✕")),
    segRow, panelBox);
  set(dialog, form);
  paintSeg();
  paintPanel();
  dialog.showModal();
}

// --- one server's page ---

// mcpServerPage is one catalogue entry: what it is and the risk it adds,
// its settings (the form or the YAML, with the save bar as the agent
// page's), the tools a probe learned about it, and the agents that name
// it. tab0 is the tab a deep link named; an unknown one falls back to the
// first, as the router's parts are untrusted.
export async function mcpServerPage(ui, name, tab0) {
  const { h, api, set, show, say } = ui;
  const page = { ui, name, srv: null, runners: [] };
  const TABS = [
    { id: "overview", label: "Overview" },
    { id: "settings", label: "Settings" },
    { id: "tools", label: "Tools" },
    { id: "used", label: "Used by" },
  ];
  let tab = TABS.some((t) => t.id === tab0) ? tab0 : "overview";
  const head = h("div", { class: "agent-top" });
  const meta = h("div", { class: "agent-meta" });
  const tabBar = h("div", {});
  const panels = {
    overview: h("div", { class: "stack" }),
    settings: h("div", { class: "stack" }),
    tools: h("div", { class: "stack" }),
    used: h("div", { class: "stack" }),
  };
  const pick = (id) => {
    tab = id;
    for (const k of Object.keys(panels)) panels[k].hidden = k !== id;
    set(tabBar, tabs(h, TABS, tab, pick));
  };
  show(h("section", { class: "mcp-root" }, head, meta, tabBar,
    panels.overview, panels.settings, panels.tools, panels.used));
  pick(tab);

  page.load = async () => {
    let srv, runners;
    try {
      [srv, runners] = await Promise.all([
        api("GET", "/api/mcp-servers/" + encodeURIComponent(name)),
        api("GET", "/api/runners").catch(() => []),
      ]);
    } catch (err) {
      // No such server, or the catalogue cannot be read: say which, and
      // give the way back.
      show(h("section", { class: "mcp-root" },
        h("div", { class: "empty" }, h("h1", {}, name),
          h("p", { class: "muted" }, err.message),
          h("a", { class: "button primary", href: "#/mcp-servers" }, "All MCP servers"))));
      return;
    }
    page.srv = srv.server;
    page.runners = Array.isArray(runners) ? runners : [];
    paintHead();
    paintOverview();
    paintSettings();
    paintTools();
    paintUsed();
    pick(tab);
  };
  // The dialogs that act on one server (Test) finish with a reload, the
  // word the list page wears; here it is the same load.
  page.reload = () => page.load();
  await page.load();

  function paintHead() {
    const srv = page.srv;
    pageHead(h, head, srv.name, [pill(h, kindOf(srv), "info")], []);
    const parts = [];
    if (srv.url) parts.push(h("span", { class: "mono" }, srv.url));
    if (srv.plugin) parts.push("plugin " + srv.plugin);
    if (srv.command) parts.push(h("span", { class: "mono" }, [srv.command, ...(srv.args || [])].join(" ")));
    if (srv.credential) parts.push("credential: " + srv.credential);
    pageMeta(h, meta, parts);
  }

  function paintOverview() {
    const srv = page.srv;
    const kind = kindOf(srv);
    const kids = [];
    kids.push(card(h, "What it is", ...describe(srv, kind)));
    kids.push(card(h, "Risk", ...riskBody(srv, kind)));
    if ((srv.tools || []).length > 0) {
      kids.push(card(h, "Tools the agent may call",
        h("p", { class: "mono" }, srv.tools.join(", ")),
        h("p", { class: "muted" }, "The agent may call only these; the server may offer more.")));
    }
    const envKeys = Object.keys(srv.env || {}).sort();
    if (envKeys.length > 0) {
      kids.push(card(h, "Environment",
        h("div", { class: "list" }, envKeys.map((k) => {
          const v = srv.env[k];
          return h("div", { class: "list-row" }, h("div", { class: "list-main" },
            h("span", { class: "mono" }, k),
            v && v.secret
              ? h("span", {}, " — secret ", h("span", { class: "mono" }, v.secret), " from the store")
              : h("span", {}, " — ", h("span", { class: "mono" }, String(v)))));
        }))));
    }
    if ((srv.egress || []).length > 0) {
      kids.push(card(h, "Its own network",
        h("p", {}, "The server's sandbox may reach: ", h("span", { class: "mono" }, srv.egress.join(", ")), ". Its launcher's registry is added to this.")));
    }
    set(panels.overview, ...kids);
  }

  // describe says, in plain words, what the server is and where it runs.
  function describe(srv, kind) {
    if (kind === "Remote") {
      const out = [h("p", {}, "A remote server at ", h("span", { class: "mono" }, srv.url), ". The agent reaches it through its own network access.")];
      if (srv.credential) {
        out.push(h("p", {}, "The runner's broker adds your credential ", h("span", { class: "mono" }, srv.credential), " for its host; the agent never sees it."));
      }
      if (isSSE(srv)) {
        out.push(h("p", {}, "SSE cannot be filtered: the agent may call every tool it offers."));
      }
      out.push(h("p", { class: "muted" }, "A harness that uses this server must allow ", h("span", { class: "mono" }, hostOf(srv.url)), " in its permissions.network.egress; the policy enforces it."));
      return out;
    }
    if (kind === "Plugin") {
      return [h("p", {}, "Runs the plugin ", h("span", { class: "mono" }, srv.plugin), " in a sandbox of its own, with the plugin's own permissions.")];
    }
    if (kind === "Package") {
      const pkg = (srv.args || []).find((a) => !a.startsWith("-")) || "";
      const registry = srv.command === "npx" ? "npm" : "PyPI";
      const pinned = srv.command === "npx" ? PIN_NPX.test(pkg) : PIN_UVX.test(pkg);
      return [h("p", {}, "Runs ", h("span", { class: "mono" }, pkg), " from the ", registry, " registry at every run, in a sandbox of its own on the runner.",
        pinned ? " Pinned to that version." : " Not pinned: it fetches the newest version at every run.")];
    }
    return [h("p", {}, "Runs ", h("span", { class: "mono" }, [srv.command, ...(srv.args || [])].join(" ")), " in a sandbox of its own on the runner.")];
  }

  // riskBody is the rating and its reasons - or, for a plugin server, the
  // word that says whose risk it is: a plugin's risk is the plugin's own,
  // linked to the runner that holds it, never a bare "safe".
  function riskBody(srv, kind) {
    if (kind === "Plugin") {
      const holder = page.runners.find((r) => ((r.plugins || []).some((p) => p.type === "mcp-server" && p.name === srv.plugin)));
      return [h("p", {}, "Risk: as plugin ", h("span", { class: "mono" }, srv.plugin),
        holder ? h("a", { href: "#/runner/" + encodeURIComponent(holder.name) }, " on " + holder.name) : null,
        " — a plugin's risk is the plugin's own: its manifest's permissions, rated where plugins are rated.")];
    }
    return [h("p", {}, h("span", { class: "risk " + srv.risk }, srv.risk)),
      (srv.riskWhy || []).length > 0 ? h("ul", { class: "explain" }, srv.riskWhy.map((r) => h("li", {}, r))) : null];
  }

  // paintSettings is the Settings tab: the form or the YAML, and the save
  // bar under them as the agent page's. The YAML is emitted from the
  // entry; switching back to the form after editing it asks first, since
  // the form cannot read what the YAML says.
  function paintSettings() {
    const srv = page.srv;
    let mode = "form";
    let form = null;
    const buildForm = () => {
      const f = serverForm(ui, srv, { editing: true, onDirty: () => bar.setDirty(true) });
      return f;
    };
    const formHost = h("div", {});
    const yamlTA = h("textarea", { class: "yaml", rows: "14", spellcheck: "false", "aria-label": "Server (YAML)", oninput: () => bar.setDirty(true) });
    const tabForm = h("button", { type: "button", class: "active", "aria-pressed": "true", onclick: () => switchMode("form") }, "Form");
    const tabYAML = h("button", { type: "button", "aria-pressed": "false", onclick: () => switchMode("yaml") }, "YAML");
    const bar = saveBar(h, {
      saveLabel: "Save",
      cleanNote: "Nothing to save yet.",
      onSave: () => save(),
      onDiscard: () => discard(),
    });
    const problem = h("div", {});
    const payload = () => {
      if (mode === "yaml") return yamlTA.value;
      const r = form.read();
      return r.error ? null : entryYAML(r.entry);
    };
    async function switchMode(m) {
      if (m === mode) return;
      if (m === "yaml") {
        yamlTA.value = payload() === null ? yamlTA.value : payload();
        mode = "yaml";
      } else {
        if (yamlTA.value !== entryYAML(srv) && !(await ask("Switching to the form drops the YAML you edited. Switch anyway?"))) return;
        form = buildForm();
        set(formHost, form.el);
        mode = "form";
      }
      formHost.hidden = mode !== "form";
      yamlTA.hidden = mode !== "yaml";
      tabForm.classList.toggle("active", mode === "form");
      tabYAML.classList.toggle("active", mode === "yaml");
      tabForm.setAttribute("aria-pressed", String(mode === "form"));
      tabYAML.setAttribute("aria-pressed", String(mode === "yaml"));
    }
    async function save() {
      set(problem);
      const y = payload();
      if (y === null) {
        set(problem, errBox(h, form.read().error));
        return;
      }
      try {
        await api("PUT", "/api/mcp-servers/" + encodeURIComponent(srv.name), { yaml: y });
        bar.setSaved();
        say("Saved " + srv.name + ".");
        await page.load();
      } catch (err) {
        set(problem, errBox(h, err.message));
      }
    }
    function discard() {
      form = buildForm();
      set(formHost, form.el);
      yamlTA.value = entryYAML(srv);
      mode = "form";
      formHost.hidden = false;
      yamlTA.hidden = true;
      tabForm.classList.add("active");
      tabYAML.classList.remove("active");
      tabForm.setAttribute("aria-pressed", "true");
      tabYAML.setAttribute("aria-pressed", "false");
      bar.setDirty(false);
      set(problem);
    }
    form = buildForm();
    set(formHost, form.el);
    yamlTA.value = entryYAML(srv);
    yamlTA.hidden = true;
    set(panels.settings,
      h("div", { class: "card" },
        h("div", { class: "editor-switch" }, h("div", { class: "segmented" }, tabForm, tabYAML)),
        formHost, yamlTA, problem),
      bar.el);
  }

  // paintTools is the Tools tab: what a probe learned, when, and the
  // button that probes again. An SSE server carries no button: the
  // sentence says why.
  function paintTools() {
    const srv = page.srv;
    const c = srv.toolsCache;
    const kids = [];
    if (c) {
      kids.push(h("p", { class: "muted" }, "Last tested on " + c.runner + " " + fmtWhen(c.at) + (c.version ? ", version " + c.version : "") + "."));
    } else {
      kids.push(h("p", { class: "muted" }, "Never tested. Testing starts the server on a runner, in its own sandbox, asks for its tools and stops it again."));
    }
    if (c && (c.tools || []).length > 0) {
      kids.push(card(h, "Tools (" + c.tools.length + ")",
        h("div", { class: "list" }, c.tools.map((t) => h("div", { class: "list-row" },
          h("div", { class: "list-main" }, h("div", { class: "mono" }, t.name),
            t.description ? h("div", { class: "muted small" }, t.description) : null))))));
    } else if (c) {
      kids.push(h("p", { class: "muted" }, "The server offered no tools."));
    }
    if (isSSE(srv)) {
      kids.push(h("p", { class: "muted" }, "Test is not available for SSE servers."));
    } else if (page.runners.length === 0) {
      kids.push(h("p", { class: "muted" }, "Add a runner to test it: the probe runs only on a runner, in its own sandbox."));
    } else {
      const sel = page.runners.length > 1
        ? h("select", { "aria-label": "Runner" }, page.runners.map((r) => h("option", { value: r.name }, r.name)))
        : null;
      const label = () => "Test on " + (sel ? sel.value : page.runners[0].name);
      const btn = h("button", {
        class: "button", type: "button",
        onclick: () => testDialog(page, srv, sel ? sel.value : page.runners[0].name),
      }, "");
      btn.textContent = label();
      if (sel) sel.addEventListener("change", () => { btn.textContent = label(); });
      kids.push(h("div", { class: "row tight" }, sel, btn));
    }
    set(panels.tools, ...kids);
  }

  // paintUsed is the Used by tab: the saved agents that name this server.
  function paintUsed() {
    const used = page.srv.usedBy || [];
    if (used.length === 0) {
      set(panels.used, h("div", { class: "card" },
        h("p", { class: "muted" }, "No agent names it yet. An agent names a server in its spec.mcp.servers.")));
      return;
    }
    set(panels.used, h("div", { class: "card" },
      h("p", { class: "muted" }, "These saved agents name it. Removing the server turns them invalid until they pick another."),
      h("div", { class: "list" }, used.map((n) => h("div", { class: "list-row" },
        h("div", { class: "list-main" }, h("a", { href: "#/harness/" + encodeURIComponent(n) }, n)))))));
  }
}