import { ask } from "./ask.js";
import { addPicker as addPickerUI, grantedRow as grantedRowUI } from "./pickers.js";
import { filterChip, pill, saveBar } from "./components.js";
import { isSSE, kindOf } from "./mcp-servers.js";
import { problemItems } from "./states.js";
import { BASES, baseOf, fmtNumber, numEngine } from "./format.js";
import { EFFORT_LEVELS } from "./levels.js";
import { formCheck, parseNumber, trim, check, checkEgressHost } from "./validate.js";
import { liveText } from "./numbox.js";
import { envNameProblem, nameProblem, secretFileProblem, urlProblem } from "./textrules.js";
// The harness editor: a form for everyone, and the same harness as YAML
// for those who want it. The form edits the harness as plain data; the
// server turns it into YAML and checks it (POST /api/harness/encode), so
// the panel on the right always explains exactly what would be saved.
//
// Picking a connection and a model copies them in, and grants what
// reaching it needs (its credential, its host and port, the own network
// for a model server there), saying so next to the choice.

const SCHEDULES = [
  ["0 * * * *", "Every hour"],
  ["0 3 * * *", "Every night at 03:00"],
  ["0 9 * * 1-5", "Weekdays at 09:00"],
  ["0 9 * * 1", "Mondays at 09:00"],
];
const TIMEOUTS = ["5m", "15m", "30m", "1h", "2h", "4h", "8h"];
const MEMORY = [512, 1024, 2048, 4096, 8192, 16384];
const APPROVAL_LABELS = {
  "http.get": "Reading from a website or API (GET)",
  "http.head": "Checking a web address (HEAD)",
  "http.post": "Sending data (POST)",
  "http.put": "Replacing data (PUT)",
  "http.patch": "Changing data (PATCH)",
  "http.delete": "Deleting data (DELETE)",
  "http.other": "Other web requests",
  "git.push": "Pushing to a Git repository",
};

// --- the document ---

const get = (doc, path) => path.split(".").reduce((o, k) => (o == null ? undefined : o[k]), doc);

function put(doc, path, value) {
  const keys = path.split(".");
  let o = doc;
  for (const k of keys.slice(0, -1)) {
    if (o[k] == null || typeof o[k] !== "object" || Array.isArray(o[k])) o[k] = {};
    o = o[k];
  }
  const last = keys[keys.length - 1];
  if (value === undefined || value === "" || value === null || (Array.isArray(value) && value.length === 0)) delete o[last];
  else o[last] = value;
}

// endpointOf splits a model endpoint URL into what its egress rule needs.
function endpointOf(url) {
  try {
    const u = new URL(url);
    return { host: u.hostname.toLowerCase(), port: Number(u.port) || (u.protocol === "http:" ? 80 : 443) };
  } catch {
    return null;
  }
}

// --- the editor ---

export async function harnessEditor(ui, name, template, opts) {
  const { h, api, set, show, fail } = ui;
  // opts.embed wears the editor inside another page - the agent's Settings
  // tab: the page provides the container and hears about every change, and
  // the sticky save bar under the form is the only save there. Without it
  // the editor is its own page, with its own head.
  const embed = Boolean(opts && opts.embed);
  let yamlText = template;
  if (name) {
    try {
      yamlText = (await api("GET", "/api/harnesses/" + encodeURIComponent(name))).yaml;
    } catch (err) {
      fail(err);
      return;
    }
  }
  show(h("p", { class: "muted" }, "Loading…"));
  let ctx;
  let doc;
  let localAdded = false;
  try {
    const [runners, providers, policies, limits, decoded, mcpCatalog, harnessCatalog] = await Promise.all([
      api("GET", "/api/runners"),
      api("GET", "/api/providers").then((r) => r.providers).catch(() => []),
      api("GET", "/api/policies").then((r) => r.policies).catch(() => []),
      api("GET", "/api/harness/limits"),
      api("POST", "/api/harness/decode", { yaml: yamlText }),
      // The catalogue the picker offers; a Control Center without one
      // (or without the file) simply offers nothing.
      api("GET", "/api/mcp-servers").then((r) => r.servers || []).catch(() => []),
      // The harness catalogue: what each harness gives every agent, so the
      // Basics card can show the effective thinking budget and the box can
      // say what an override falls back to.
      api("GET", "/api/harness-catalog").then((r) => r.harnesses || []).catch(() => []),
    ]);
    const store = await api("GET", "/api/credentials").then((r) => r.credentials).catch(() => []);
    const variables = await api("GET", "/api/variables").then((r) => r.variables).catch(() => []);
    const sets = await api("GET", "/api/sets").then((r) => r.sets).catch(() => []);
    const harnessList = await api("GET", "/api/harnesses").catch(() => []);
    const harnesses = Array.isArray(harnessList) ? harnessList : [];
    ctx = { runners, providers, policies, limits, store, variables, sets, credentials: new Map(), models: new Map(), harnesses, mcpServers: mcpCatalog, harnessCatalog };
    doc = decoded.doc;
    // An agent saved before the form carried the connection's declaration
    // keeps a rating that no longer matches its connection: the form adds
    // the declaration the connection makes now, and the save bar wears the
    // change like any other, so one Save puts the file in line.
    localAdded = declareLocalOnLoad(doc, providers);
  } catch (err) {
    fail(err);
    return;
  }

  const ed = { ui, name, ctx, doc, yaml: yamlText, mode: "form", check: null, seq: 0, timer: null,
    pickerOpen: false, pickerHost: null, template, embed,
    // The YAML view's defaults switch: on, the read-only view shows the
    // server's effective spec; defSeq keeps late answers from an earlier
    // YAML from painting over a newer one.
    showDefaults: false, defSeq: 0,
    // The page that embeds the editor hears about every change of its own,
    // and the save bar wears the same word.
    onDirty: (opts && opts.onDirty) || null, bar: null,
    // Where a person left the "Advanced" section (advUser: they touched
    // it at all). Until then it opens by itself when the harness names
    // MCP servers or A2A agents: a chosen list of allowed tools must not
    // hide behind a closed summary.
    advOpen: false, advUser: false };
  // One listener for whichever policy picker is mounted: Escape closes
  // it. The editor is one page, so one listener is enough and a
  // re-render can never orphan it.
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && ed.pickerOpen) closePicker(ed);
  });
  ed.panel = h("div", { class: "card" });
  ed.formBox = h("div", { class: "agent-form" });
  ed.text = h("textarea", { class: "yaml", spellcheck: "false", "aria-label": "Agent (YAML)", hidden: true });
  // The YAML view's own tools, above the text area: the defaults switch,
  // the download and the import. The switch shows the effective spec -
  // the server's, defaults and all - and marks the lines a default
  // filled in; the text area underneath keeps exactly what was written.
  ed.fileInput = h("input", { type: "file", accept: ".yaml,.yml", hidden: true, "aria-label": "Import agent YAML" });
  ed.fileInput.addEventListener("change", () => importFile(ed));
  ed.defBox = h("input", { type: "checkbox", class: "switch", "aria-label": "Show defaults" });
  ed.defBox.addEventListener("change", () => setDefaults(ed, ed.defBox.checked));
  ed.tools = h("div", { class: "yaml-tools", hidden: true },
    h("label", { class: "yaml-def-toggle" }, ed.defBox, h("span", {}, "Show defaults")),
    h("button", { type: "button", onclick: () => downloadYAML(ed) }, "Download"),
    h("button", { type: "button", onclick: () => ed.fileInput.click() }, "Import"),
    ed.fileInput);
  ed.importErr = h("p", { class: "error-text yaml-import-err", hidden: true });
  // The legend above the defaults view answers the question the view
  // raises: "do I see all settings?". Its "off" half takes its words from
  // what the policy engine says of an empty harness - no network access at
  // all, no credentials, nothing installed, no other agents started - so
  // the line stays true as the engine's own wording moves.
  ed.legend = h("p", { class: "muted yaml-legend", hidden: true },
    "Grey lines are defaults. What is not listed is off: no network access at all, " +
    "no credentials or secrets, no tools installed, no other agents started.");
  ed.pre = h("pre", { class: "yaml-defaults", hidden: true, "aria-label": "Agent (YAML with defaults)" });
  ed.runBtn = h("button", { class: "primary", onclick: () => ui.runDialog(ed.yaml) }, "Run…");
  ed.saveBtn = h("button", { onclick: () => save(ed) }, "Save");
  // Let the embedding page save and check the blocked state itself (the agent
  // page's "Run now" offers "Save and run" without a round trip through a
  // button click). save answers the name it stored the agent under, or "".
  ed.save = () => save(ed);
  ed.isBlocked = () => !!(ed.blockers && ed.blockers.size);
  const tabForm = h("button", { type: "button", class: embed ? undefined : "tab active", "aria-pressed": "true", onclick: () => switchMode(ed, "form") }, "Form");
  const tabYAML = h("button", { type: "button", class: embed ? undefined : "tab", "aria-pressed": "false", onclick: () => switchMode(ed, "yaml") }, "YAML");
  ed.tabs = { form: tabForm, yaml: tabYAML };
  ed.text.addEventListener("input", () => {
    ed.yaml = ed.text.value;
    if (ed.bar) ed.bar.setDirty(true);
    if (ed.onDirty) ed.onDirty(true);
    schedule(ed, () => checkYAML(ed));
  });
  // Embedded, the save bar under the form is the only save: the head with
  // its own buttons belongs to the standalone page alone.
  if (embed) {
    ed.bar = saveBar(h, {
      saveLabel: "Save",
      cleanNote: "Nothing to save yet.",
      onSave: () => save(ed),
      onDiscard: () => discard(ed),
    });
    opts.embed(h("div", { class: "settings-editor" },
      h("div", { class: "editor-switch" },
        h("div", { class: "segmented" }, tabForm, tabYAML)),
      h("div", { class: "editor" }, h("div", {}, ed.formBox, ed.tools, ed.importErr, ed.text, ed.legend, ed.pre), ed.panel),
      ed.bar.el), ed);
  } else {
    show(
      h("div", { class: "head" },
        h("div", {}, h("h1", {}, name || "New agent"),
          h("p", { class: "muted" }, "Say what the agent should do and what it may use. Everything you do not allow is denied; the right side says in plain words what it may do.")),
        h("div", { class: "actions" }, ed.saveBtn, ed.runBtn,
          name && h("button", { onclick: () => remove(ed) }, "Delete"),
          h("a", { class: "button", href: "#/agents" }, "Back"))),
      h("div", { class: "tabs", role: "tablist" }, tabForm, tabYAML),
      h("div", { class: "editor" }, h("div", {}, ed.formBox, ed.tools, ed.importErr, ed.text, ed.legend, ed.pre), ed.panel));
  }

  // The declaration the form added on load is the form's own, not the
  // person's: the save bar wears it so one Save puts the file in line, but
  // the page's leave guard stays quiet - leaving with no change of the
  // person's own is not losing work, and must not ask.
  if (localAdded) {
    if (ed.bar) ed.bar.setDirty(true);
    schedule(ed, () => encode(ed));
  }
  await loadCredentials(ed);
  render(ed);
  validateName(ed);
  await encode(ed);
  return ed; // the agent page saves through it before a run
}

function schedule(ed, fn) {
  clearTimeout(ed.timer);
  ed.timer = setTimeout(fn, 300);
}

// changed is called by every field: the form's data changed.
function changed(ed, rerender) {
  if (ed.bar) ed.bar.setDirty(true);
  if (ed.onDirty) ed.onDirty(true);
  if (rerender) render(ed);
  schedule(ed, () => encode(ed));
}

// NAME_RE is the server's syntax for metadata.name (internal/spec/validate.go):
// 1-63 lowercase letters, digits or '-', starting and ending with a letter
// or digit. The form answers it as it is typed: a name the server would
// refuse says so under the field at once and keeps Save dead.
const NAME_RE = /^[a-z0-9]([a-z0-9\-]{0,61}[a-z0-9])?$/;

// A field the server would refuse blocks Save until it is fixed, so a person
// is not left clicking a dead button. Several fields can be bad at once, so
// the block is a SET of keys (the name, each number path) and Save unlocks
// only when the set is empty - the save bar's own setBlocked is a single
// boolean, so it is driven from this aggregate.
function recomputeBlock(ed) {
  const blocked = !!(ed.blockers && ed.blockers.size > 0);
  if (ed.bar) ed.bar.setBlocked(blocked);
  // Standalone (no bar): Save is the head button, gated by the server check.
  // Fold the client block into it so a bad field locks it too.
  if (ed.saveBtn) ed.saveBtn.disabled = !(ed.check && ed.check.valid) || blocked;
}
function setBlock(ed, key, on) {
  if (!ed.blockers) ed.blockers = new Set();
  if (on) ed.blockers.add(key); else ed.blockers.delete(key);
  recomputeBlock(ed);
}

// clearBlocks forgets what the fields of a part said when that part is drawn
// anew: a row that is gone must not hold Save.
function clearBlocks(ed, prefix) {
  for (const k of [...(ed.blockers || [])]) if (k.startsWith(prefix)) setBlock(ed, k, false);
}

function validateName(ed) {
  const name = get(ed.doc, "metadata.name") || "";
  const ok = NAME_RE.test(name);
  if (ed.nameErr) {
    ed.nameErr.hidden = ok;
    ed.nameErr.textContent = ok ? "" : (name === ""
      ? "Give the agent a name."
      : "Names are 1-63 lowercase letters, digits or '-', starting and ending with a letter or digit.");
  }
  setBlock(ed, "name", !ok);
  return ok;
}

async function encode(ed) {
  const mine = ++ed.seq;
  try {
    const r = await ed.ui.api("POST", "/api/harness/encode", { doc: ed.doc });
    if (mine !== ed.seq) return;
    ed.yaml = r.yaml;
    showCheck(ed, r.check);
    // The defaults view shows the YAML as it is: when the form changed
    // it under the switch, the view follows.
    if (ed.showDefaults) refreshDefaults(ed);
  } catch (err) {
    ed.ui.fail(err);
  }
}

async function checkYAML(ed) {
  const mine = ++ed.seq;
  try {
    const c = await ed.ui.api("POST", "/api/check", { yaml: ed.yaml });
    if (mine !== ed.seq) return;
    showCheck(ed, c);
  } catch (err) {
    ed.ui.fail(err);
  }
}

function showCheck(ed, c) {
  ed.check = c;
  ed.ui.set(ed.panel, ...(ed.ui.checkBlock ? ed.ui.checkBlock(c) : defaultCheckBlock(ed.ui, c)));
  ed.runBtn.disabled = !c.valid;
  // A client field-block stays in force even while the server check re-runs.
  recomputeBlock(ed);
}

// --- the YAML view's tools ---

// MAX_IMPORT_BYTES is the import's ceiling: a harness's prompt alone may
// be 256 KiB, and a file over that is not one.
const MAX_IMPORT_BYTES = 256 * 1024;

// syncYamlViews shows what the YAML mode wears: the tools, the text area
// or - with the switch on - the read-only defaults view, and never a
// stale import error.
function syncYamlViews(ed) {
  const yamlMode = ed.mode === "yaml";
  ed.tools.hidden = !yamlMode;
  ed.text.hidden = !yamlMode || ed.showDefaults;
  ed.pre.hidden = !yamlMode || !ed.showDefaults;
  ed.legend.hidden = ed.pre.hidden;
  if (!yamlMode) ed.importErr.hidden = true;
}

// setDefaults turns the switch: on, the page shows the server's effective
// spec; off, the text area comes back exactly as it was.
async function setDefaults(ed, on) {
  ed.showDefaults = Boolean(on);
  syncYamlViews(ed);
  if (ed.showDefaults) await refreshDefaults(ed);
}

// refreshDefaults asks the server for the effective spec and paints it:
// one line per row, the default-only ones muted. The server applies the
// defaults; the page never guesses what a default is.
async function refreshDefaults(ed) {
  const { h } = ed.ui;
  const mine = ++ed.defSeq;
  ed.importErr.hidden = true;
  try {
    const r = await ed.ui.api("POST", "/api/harness/defaults", { yaml: ed.yaml });
    if (mine !== ed.defSeq) return;
    // The lines are the server's verbatim: every line but the last wears
    // the newline that ends it, so the view spells the document out.
    const lines = r.lines || [];
    ed.ui.set(ed.pre, ...lines.map((l, i) =>
      h("span", l.def ? { class: "yaml-def" } : undefined,
        l.text + (i < lines.length - 1 ? "\n" : ""))));
  } catch (err) {
    if (mine !== ed.defSeq) return;
    ed.ui.set(ed.pre, h("span", { class: "error-text" },
      "The defaults view needs YAML the parser accepts: " + err.message));
  }
}

// downloadYAML saves the agent as YAML: the stored document for a saved
// agent - not the defaults view, and not unsaved edits - and the editor's
// text for a new one. The spec holds secret names, never values, so the
// file carries no secret.
async function downloadYAML(ed) {
  const { api, fail, h } = ed.ui;
  let yaml = ed.yaml;
  if (ed.name) {
    try {
      yaml = (await api("GET", "/api/harnesses/" + encodeURIComponent(ed.name))).yaml;
    } catch (err) {
      fail(err);
      return;
    }
  }
  const name = String(ed.name || get(ed.doc, "metadata.name") || "agent").replace(/[^\w.-]+/g, "-");
  const url = URL.createObjectURL(new Blob([yaml], { type: "text/yaml" }));
  const a = h("a", { href: url, download: name + ".yaml" });
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

// importFile reads a picked file and hands it to importYAML: a file over
// the ceiling is refused before it is read.
async function importFile(ed) {
  const f = ed.fileInput.files && ed.fileInput.files[0];
  ed.fileInput.value = "";
  if (!f) return;
  if (f.size > MAX_IMPORT_BYTES) {
    importFail(ed, "That file is too big: an agent is at most 256 KiB.");
    return;
  }
  let text;
  try {
    text = await f.text();
  } catch {
    importFail(ed, "The file cannot be read.");
    return;
  }
  await importYAML(ed, text);
}

// importYAML checks a file with the strict decoder and, when it is this
// agent, puts it in the editor: nothing is stored until Save. A file for
// another agent, or one that is not a valid agent, says why and changes
// nothing.
async function importYAML(ed, text) {
  const { api, say } = ed.ui;
  let c;
  try {
    c = await api("POST", "/api/check", { yaml: text });
  } catch (err) {
    importFail(ed, "The file cannot be checked: " + err.message);
    return;
  }
  if (!c.valid) {
    importFail(ed, "That is not a valid agent: " + (c.errors || []).join("; "));
    return;
  }
  if (ed.name && c.name !== ed.name) {
    importFail(ed, "That file is the agent \"" + c.name + "\", not \"" + ed.name +
      "\". Open the agent it names, or save it under its own name.");
    return;
  }
  ed.importErr.hidden = true;
  ed.yaml = text;
  ed.text.value = text;
  try {
    // The form's data follows the text, so the Form tab shows the file
    // too; the check passed on the same text, so this cannot fail.
    ed.doc = (await api("POST", "/api/harness/decode", { yaml: text })).doc;
    ed.typed = {};
  } catch {
    // Unreachable in practice: the check parsed this very text.
  }
  if (ed.bar) ed.bar.setDirty(true);
  if (ed.onDirty) ed.onDirty(true);
  showCheck(ed, c);
  validateName(ed);
  if (ed.showDefaults) refreshDefaults(ed);
  say("Imported. Nothing is stored until you Save.");
}

function importFail(ed, msg) {
  ed.importErr.textContent = msg;
  ed.importErr.hidden = false;
}

// defaultCheckBlock is the plain-words summary under the form for pages
// that bring no checkBlock of their own: what the harness may do, or why
// it is not valid yet. A page with a badge (the app shell) passes one and
// gets the coloured word; without it the risk is spelled out.
function defaultCheckBlock(ui, c) {
  const h = ui.h;
  if (!c.valid) {
    return [h("h2", {}, "Not valid yet"), h("ul", { class: "explain errors" }, problemItems(h, c.errors))];
  }
  // The reasons and the explanation are two different readings: the
  // reasons say why the risk is what it is and belong in the open, the
  // explanation is the whole story in lines and belongs in a fold, closed
  // by default, so the panel never runs below the save bar.
  return [
    h("h2", {}, "What it may do"),
    h("p", {}, "Risk: ", ui.badge ? ui.badge(c.risk, c.risk) : String(c.risk || "unknown")),
    (c.reasons || []).length > 0 && h("h3", { class: "check-why" },
      "Why " + (c.risk === "high" ? "high risk" : "this risk")),
    (c.reasons || []).length > 0 && h("ul", { class: "explain" }, c.reasons.map((r) => h("li", {}, "Because it " + r))),
    // The explanation is help text, not a setting: it wears the info box,
    // shown, instead of hiding behind a disclosure.
    (c.explain || []).length > 0 && h("div", { class: "info-box" },
      c.explain.map((l) => h("span", {}, l))),
    (c.supervises || []).length > 0 && h("p", {}, "It will supervise: ", h("strong", {}, c.supervises.join(", "))),
  ];
}

async function switchMode(ed, mode) {
  if (mode === ed.mode) return;
  if (mode === "yaml") {
    clearTimeout(ed.timer);
    await encode(ed);
    ed.text.value = ed.yaml;
    // The text is what would be saved, without what a field refused.
    ed.typed = {};
    for (const p of ["num:", "text:", "row:", "secret:"]) clearBlocks(ed, p);
  } else {
    // The YAML may have been edited: read it back into the form.
    try {
      ed.doc = (await ed.ui.api("POST", "/api/harness/decode", { yaml: ed.text.value })).doc;
      ed.typed = {};
    } catch (err) {
      ed.ui.say("The YAML cannot be shown as a form: " + err.message, true);
      return;
    }
    render(ed);
    await encode(ed);
  }
  ed.mode = mode;
  ed.formBox.hidden = mode !== "form";
  syncYamlViews(ed);
  ed.tabs.form.classList.toggle("active", mode === "form");
  ed.tabs.yaml.classList.toggle("active", mode === "yaml");
  // The segmented switch wears its choice in the attribute, the way every
  // other segmented control does; the .tab class wears it for the
  // standalone page's underlined tabs.
  ed.tabs.form.setAttribute("aria-pressed", String(mode === "form"));
  ed.tabs.yaml.setAttribute("aria-pressed", String(mode === "yaml"));
}

async function save(ed) {
  const { api, say, fail } = ed.ui;
  if (ed.mode === "form") {
    clearTimeout(ed.timer);
    await encode(ed);
  }
  try {
    // replaces names the harness being edited ("" for a new one): saving
    // under another existing name is refused unless confirmed.
    let r;
    try {
      r = await api("PUT", "/api/harnesses", { yaml: ed.yaml, replaces: ed.name || "" });
    } catch (err) {
      if (err.status !== 409 || !err.data || !err.data.exists) throw err;
      if (!(await ask("An agent named " + err.data.exists + " already exists. Replace it with this one?"))) return "";
      r = await api("PUT", "/api/harnesses", { yaml: ed.yaml, replaces: err.data.exists });
    }
    if (ed.bar) ed.bar.setSaved();
    if (ed.onDirty) ed.onDirty(false);
    say("Saved " + r.name + ".");
    // Embedded, a renamed agent keeps its place: the new name's Settings
    // tab is where the form now lives.
    if (r.name !== ed.name) {
      location.hash = ed.embed
        ? "#/agent/" + encodeURIComponent(r.name) + "/settings"
        : "#/harness/" + encodeURIComponent(r.name);
    }
    return r.name;
  } catch (err) {
    fail(err);
    return "";
  }
}

// discard puts the form back to what the server holds: the same read the
// page made when it opened, so "Discard" means what it says.
async function discard(ed) {
  try {
    const yaml = ed.name
      ? (await ed.ui.api("GET", "/api/harnesses/" + encodeURIComponent(ed.name))).yaml
      : ed.template;
    ed.yaml = yaml;
    ed.doc = (await ed.ui.api("POST", "/api/harness/decode", { yaml })).doc;
    ed.typed = {};
    ed.mode = "form";
    ed.formBox.hidden = false;
    syncYamlViews(ed);
    ed.tabs.form.classList.add("active");
    ed.tabs.yaml.classList.remove("active");
    ed.tabs.form.setAttribute("aria-pressed", "true");
    ed.tabs.yaml.setAttribute("aria-pressed", "false");
    render(ed);
    await encode(ed);
    if (ed.bar) ed.bar.setDirty(false);
    validateName(ed);
    if (ed.onDirty) ed.onDirty(false);
  } catch (err) {
    ed.ui.fail(err);
  }
}

// deleteAgent removes one agent, asking by name first: the form's Delete
// button and the All agents list's row menu share this, so both ask the
// same question and both land on the list afterwards.
//
// Its schedules go with it: a runner keeps its own copy of what it starts, so
// a schedule left behind would go on starting an agent the library no longer
// has. They go first - an agent whose schedule could not be stopped stays,
// where a person can still find it.
export async function deleteAgent(ui, name) {
  const { api, say, fail, refreshSidebar } = ui;
  const got = await api("GET", "/api/schedules").catch((err) => ({ schedules: [], errors: { "The Control Center": err.message } }));
  const mine = (got.schedules || []).filter((s) => s.harness === name);
  const down = Object.keys(got.errors || {});
  const n = mine.length;
  if (!(await ask("Delete the agent " + name + "?"
    + (n ? " Its " + (n === 1 ? "schedule is" : n + " schedules are") + " deleted with it, so nothing starts it again." : "")
    + " Jobs that already ran are kept."
    + (down.length ? "\n\n" + down.join(", ") + (down.length === 1 ? " does" : " do") + " not answer: a schedule there would keep starting it. Look at the Schedules page when it answers again." : ""),
  "Delete"))) return;
  try {
    for (const s of mine) await api("DELETE", "/api/runners/" + encodeURIComponent(s.runner) + "/schedules/" + encodeURIComponent(s.id));
    await api("DELETE", "/api/harnesses/" + encodeURIComponent(name));
    say("Deleted " + name + (n ? " and its " + (n === 1 ? "schedule" : n + " schedules") : "") + ".");
    location.hash = "#/agents";
    // The sidebar and the list drop the row now, not on the next poll.
    if (refreshSidebar) refreshSidebar();
  } catch (err) {
    fail(err);
  }
}

async function remove(ed) {
  await deleteAgent(ed.ui, ed.name);
}

// --- what the runners offer ---

const targetOf = (doc) => get(doc, "spec.target") || "local";

// runnersFor are the reachable runners a harness with target runs on. A
// target that pins a local runner ("local:<name>") matches that one
// runner by name; the plain "local" matches every local runner.
const runnersFor = (ed, target) => ed.ctx.runners.filter((r) => {
  if (!r.status) return false;
  if (target.startsWith("local:")) return r.status.target === "local" && r.name === target.slice("local:".length);
  return r.status.target === target;
});

async function loadCredentials(ed) {
  const target = targetOf(ed.doc);
  if (ed.ctx.credentials.has(target)) return;
  const names = new Set();
  await Promise.all(runnersFor(ed, target).map((r) =>
    ed.ui.api("GET", "/api/runners/" + encodeURIComponent(r.name) + "/credentials")
      .then((l) => l.credentials.forEach((c) => names.add(c.name)))
      .catch(() => {})));
  ed.ctx.credentials.set(target, [...names].sort());
}

// --- the form ---

// Drawing the form anew makes every field anew. What stood in one and was
// refused is not in the document, so it is carried over by hand: the field
// shows it again with its reason. A field that is not drawn any more (a cron,
// after "When I start it") takes its block along - a dead Save with nothing on
// the page to fix is worse than no check.
function render(ed) {
  ed.retyped = ed.typed || {};
  ed.typed = {};
  ed.recheck = [];
  for (const p of ["num:", "text:", "row:", "secret:"]) clearBlocks(ed, p);
  draw(ed);
  for (const again of ed.recheck) again();
  ed.retyped = {};
}

// refused remembers what a field holds while it is refused; undefined forgets
// it. again says it once more after a redraw.
function refused(ed, path, raw) {
  if (!ed.typed) ed.typed = {};
  if (raw === undefined) delete ed.typed[path]; else ed.typed[path] = raw;
}
function again(ed, path, el, run) {
  const raw = (ed.retyped || {})[path];
  if (raw === undefined) return;
  el.value = raw;
  ed.recheck.push(run);
}

function draw(ed) {
  const { h, set } = ed.ui;
  set(ed.formBox,
    section(ed, "Basics", basics(ed), "name, where it runs, which harness"),
    section(ed, "Task", task(ed), "what the agent should do"),
    section(ed, "Model", model(ed), "which model it thinks with"),
    section(ed, "When it runs", trigger(ed), "now, on a schedule, or on a loop"),
    section(ed, "Safety limits", limits(ed), "time, tokens and money it may spend"),
    section(ed, "Internet and network", network(ed), "where it may connect"),
    section(ed, "Secrets and variables", [
      ...setsPart(ed),
      h("h3", {}, "Secrets the agent reads"), ...secrets(ed),
      h("h3", {}, "Secrets added to web requests"), ...credentials(ed),
      h("h3", {}, "Variables"), ...variablesPart(ed)], "what it may read and what it may add"),
    section(ed, "Tools", tools(ed), "packages it may install"),
    section(ed, "MCP servers", mcpSection(ed), "services and packages it may use"),
    section(ed, "Ask me first", approvals(ed), "decisions that wait for you"),
    section(ed, "Supervising", supervising(ed), "who watches it and what it watches"),
    (() => {
      const d = h("details", { class: "form-section card" },
        h("summary", {}, "Advanced: helper agents, other agents"), ...advanced(ed));
      // A person's own open/close wins from then on (advOpen is where
      // they left it); until they touched it, a harness that names A2A
      // agents opens it so its fields are not hidden.
      d.open = ed.advUser ? ed.advOpen : (get(ed.doc, "spec.a2a.agents") || []).length > 0;
      d.addEventListener("toggle", () => { ed.advUser = true; ed.advOpen = d.open; });
      return d;
    })());
}

// section is one card of the form: the runner page's card header (the
// words at fifteen pixels, the explanation at the right, a line under
// them) over the fields. The hint is short on purpose - it names what the
// card is for, not how it works.
function section(ed, title, children, hint) {
  const { h } = ed.ui;
  return h("section", { class: "card form-section" },
    h("h3", { class: "card-title" }, [h("span", {}, title), h("small", { class: "card-why" }, hint || "")]),
    h("div", { class: "form-stack" }, ...children));
}

const help = (h, t) => h("span", { class: "muted note" }, t);

// text binds an input to a path.
function text(ed, path, attrs, transform = (v) => v) {
  const el = ed.ui.h("input", { autocomplete: "off", name: path, ...attrs, value: get(ed.doc, path) ?? "" });
  el.addEventListener("input", () => {
    put(ed.doc, path, transform(el.value.trim() === "" ? undefined : el.value));
    changed(ed);
  });
  return el;
}

// A number field is a plain text box, not type=number: a number box silently
// throws away what it cannot parse (typing "e" leaves an empty field, so the
// person sees no error and the form looks fine until Save fails), whereas a
// text box keeps their keystrokes, shows why it is refused, and refuses to
// save until fixed. The value stored is the parsed number (grouping stripped),
// so what the field checked is exactly what the file carries.
function number(ed, path, attrs) {
  const { h } = ed.ui;
  // softHint is an optional (parsedNumber) => string | null. Its message is a
  // gentle note under the field that never blocks saving (unlike formCheck's
  // error) - e.g. a max-turns value a task will almost surely blow past.
  const { softHint, ...inputAttrs } = attrs;
  const el = h("input", { autocomplete: "off", name: path, type: "text", inputmode: "numeric", ...inputAttrs, value: get(ed.doc, path) ?? "" });
  const errId = path.replace(/[^a-z0-9]+/gi, "-") + "-err";
  let err = null;
  if (softHint) {
    let soft = null;
    const showSoft = () => {
      const msg = softHint(parseNumber(path, trim(el.value)));
      if (msg) {
        if (!soft) {
          soft = h("p", { class: "field-hint" });
          const lab = el.closest && el.closest("label");
          if (lab) lab.appendChild(soft);
        }
        soft.hidden = false;
        soft.textContent = msg;
      } else if (soft) {
        soft.hidden = true;
      }
    };
    el.addEventListener("input", showSoft);
    showSoft(); // a value already in the field shows its note at once
  }
  const run = () => {
    const t = trim(el.value);
    if (t !== el.value) el.value = t; // trim a pasted " 8000 " where it is shown
    const msg = formCheck(path, el.value);
    if (msg) {
      if (!err) {
        err = h("p", { class: "field-error", id: errId });
        const lab = el.closest && el.closest("label");
        if (lab) lab.appendChild(err);
      }
      err.hidden = false;
      err.textContent = msg;
      el.classList.add("invalid");
      el.setAttribute("aria-invalid", "true");
      el.setAttribute("aria-describedby", errId);
      setBlock(ed, "num:" + path, true);
      refused(ed, path, el.value);
      put(ed.doc, path, undefined);
    } else {
      if (err) err.hidden = true;
      el.classList.remove("invalid");
      el.setAttribute("aria-invalid", "false");
      setBlock(ed, "num:" + path, false);
      refused(ed, path);
      const n = parseNumber(path, el.value);
      put(ed.doc, path, el.value.trim() === "" || Number.isNaN(n) ? undefined : n);
    }
  };
  el.addEventListener("input", () => { run(); changed(ed); });
  again(ed, path, el, run);
  return el;
}

// textChecked is text() for a field the server constrains by pattern (a cron,
// a duration): a plain text box that keeps what is typed, shows the server's
// own words under it, and holds Save until it is fixed - the same contract as
// number(), for text. `rule` is (value) => null | message; empty passes unless
// the field is required.
function textChecked(ed, path, rule, attrs = {}, transform = (v) => v) {
  const { h } = ed.ui;
  const el = h("input", { autocomplete: "off", name: path, ...attrs, value: get(ed.doc, path) ?? "" });
  const errId = path.replace(/[^a-z0-9]+/gi, "-") + "-err";
  let err = null;
  const run = () => {
    const raw = el.value;
    const msg = attrs.required && raw.trim() === "" ? "Enter a value." : rule(raw);
    if (msg) {
      if (!err) {
        err = h("p", { class: "field-error", id: errId });
        const lab = el.closest && el.closest("label");
        if (lab) lab.appendChild(err);
      }
      err.hidden = false;
      err.textContent = msg;
      el.classList.add("invalid");
      el.setAttribute("aria-invalid", "true");
      el.setAttribute("aria-describedby", errId);
      setBlock(ed, "text:" + path, true);
      refused(ed, path, raw);
      put(ed.doc, path, undefined);
    } else {
      if (err) err.hidden = true;
      el.classList.remove("invalid");
      el.setAttribute("aria-invalid", "false");
      setBlock(ed, "text:" + path, false);
      refused(ed, path);
      put(ed.doc, path, raw.trim() === "" ? undefined : transform(raw));
    }
  };
  const typed = () => { run(); changed(ed); };
  // Exposed so a caller that sets the value another way (a preset select) can
  // re-run the same check and clear a stale block.
  el.__validate = typed;
  el.addEventListener("input", typed);
  again(ed, path, el, run);
  return el;
}

function select(ed, path, options, attrs = {}, rerender = false) {
  const { h } = ed.ui;
  const current = get(ed.doc, path) ?? "";
  const opts = options.slice();
  if (current !== "" && !opts.some(([v]) => String(v) === String(current))) opts.push([current, String(current)]);
  const el = h("select", { name: path, ...attrs }, opts.map(([v, label, a]) => h("option", { value: String(v), selected: String(v) === String(current), ...(a || {}) }, label)));
  el.addEventListener("change", () => {
    put(ed.doc, path, el.value === "" ? undefined : el.value);
    changed(ed, rerender);
  });
  return el;
}

function checkbox(ed, label, checked, onChange) {
  const { h } = ed.ui;
  const box = h("input", { type: "checkbox", checked });
  box.addEventListener("change", () => onChange(box.checked));
  return h("label", { class: "check" }, box, label);
}

function basics(ed) {
  const { h } = ed.ui;
  const targets = [...new Set(ed.ctx.runners.map((r) => r.status && r.status.target).filter(Boolean))].sort();
  if (!targets.includes("local")) targets.unshift("local");
  // A Mac with more than one local runner offers each by name: the plain
  // "local" means any of them, and "local:<name>" pins one. With a single
  // local runner the plain "local" is that runner, so nothing is added.
  const locals = ed.ctx.runners.filter((r) => r.status && r.status.target === "local");
  if (locals.length > 1) for (const r of locals) targets.push("local:" + r.name);
  // Name first: the option wears the runner's own name from the runner
  // list and, after it, where the runner sits - "this Mac" or the ssh
  // host. The raw target is the option's value and its title, never its
  // face: a target is an address, and an address cut short in the closed
  // face tells the owner nothing about the machine they are picking.
  const target = select(ed, "spec.target", targets.map((t) => {
    const names = runnersFor(ed, t).map((r) => r.name);
    // The plain "local" is a kind of runner, not one runner: its face says
    // so and lists them, instead of reading like one long name.
    let face;
    if (t === "local") face = "any runner on this Mac" + (names.length ? " (" + names.join(", ") + ")" : "");
    else if (t.startsWith("local:")) face = (names.join(", ") || t) + " · this Mac";
    else if (t.startsWith("server:")) face = (names.join(", ") || t) + " · ssh " + t.slice("server:".length);
    else face = t;
    return [t, face, { title: t }];
  }), {}, true);
  target.addEventListener("change", async () => {
    await loadCredentials(ed);
    render(ed);
  });
  const images = [...new Set(runnersFor(ed, targetOf(ed.doc)).flatMap((r) => r.status.images))];
  if (images.length === 0) images.push("base", "claude-code");
  if (!get(ed.doc, "spec.runtime")) put(ed.doc, "spec.runtime", "claude-code");
  // The default follows the agent: a harness with an agent runs in the
  // image that holds one. Stored harnesses with no image keep resolving
  // through the spec's own default; nothing here rewrites them.
  if (!get(ed.doc, "spec.sandbox.image") && get(ed.doc, "spec.runtime")) {
    put(ed.doc, "spec.sandbox.image", "claude-code");
  }
  // Only images that carry an agent are offered. The empty base image
  // holds none and validation refuses the combination anyway, so offering
  // it is a dead end. A stored harness that still names base keeps it on
  // screen - greyed out, not selectable - until the person picks the agent
  // image; the stored file is not rewritten behind their back.
  const savedImage = get(ed.doc, "spec.sandbox.image") || "";
  // The harnesses this runner's images carry, with the version each carries:
  // the picker's face is the harness's words plus that version, and its value
  // stays the image name the spec stores. A runner that reports no harnesses
  // still offers the images it holds.
  const imageOpts = [];
  for (const r of runnersFor(ed, targetOf(ed.doc))) {
    for (const [image, list] of Object.entries((r.status && r.status.harnesses) || {})) {
      if (baseOf(image)) continue; // the same program on another base: see basePicker
      for (const hv of list || []) {
        if (!imageOpts.some(([v]) => v === hv.name)) imageOpts.push([hv.name, harnessLabel(hv.name, hv.version)]);
      }
    }
  }
  if (imageOpts.length === 0) {
    // No runner reported a version for these images (an old image, or a
    // runner that reads no manifest): the option says so, and never
    // invents a version or a "(with the agent)" gloss.
    for (const i of images.filter((i) => i !== "base")) imageOpts.push([i, harnessLabel(i) + " (version not reported)"]);
  }
  if (savedImage === "base") {
    imageOpts.unshift(["base", IMAGE_LABELS.base, { disabled: true }]);
  }
  const nameEl = text(ed, "metadata.name", { required: true, pattern: NAME_RE.source, placeholder: "my-agent" });
  ed.nameErr = h("p", { class: "field-error", hidden: true });
  nameEl.addEventListener("input", () => validateName(ed));
  return [
    h("label", {}, "Name", nameEl, ed.nameErr,
      help(h, "Lowercase letters, digits and '-'. Saving under a new name makes a copy.")),
    h("label", {}, "Description", text(ed, "metadata.description", { placeholder: "What this agent is for (optional)" })),
    h("div", { class: "row" },
      h("label", {}, "Runs on", target,
        help(h, "The machine that runs it. Each runner holds its own images and its own limits.")),
      h("label", {}, "Harness", select(ed, "spec.sandbox.image", imageOpts, {}, true),
        help(h, "The agent program that runs in the sandbox. Only the harnesses this runner's images carry are offered."))),
    basePicker(ed),
    fromHarnessBox(ed),
    imageWarning(ed),
  ];
}

// basePicker chooses the distribution inside the sandbox (ADR-0035). It is
// there only when there is a choice: a runner this agent may run on has a
// second base, or the agent names one already - which then stays on screen
// even where no runner has it, with the way out under it.
function basePicker(ed) {
  const { h } = ed.ui;
  const image = get(ed.doc, "spec.sandbox.image") || "";
  const chosen = get(ed.doc, "spec.sandbox.base") || "";
  const carried = Object.keys(BASES).filter((b) => runnersFor(ed, targetOf(ed.doc)).some((r) => ((r.status && r.status.images) || []).includes(image + "-" + b)));
  // What the harness gives when the agent names none; choosing Alpine is then
  // a choice of its own and is written down.
  const given = ((ed.ctx.harnessCatalog || []).find((x) => x.name === image) || {}).base || "";
  if (!carried.length && !BASES[given] && (!chosen || chosen === "alpine")) return null;
  const opts = BASES[given]
    ? [["", "use harness (" + BASES[given].name + ")"], ["alpine", "Alpine"]]
    : [["", "Alpine (the default)"]];
  if (chosen === "alpine" && !BASES[given]) opts.push(["alpine", "Alpine"]);
  opts.push(...carried.map((b) => [b, BASES[b].name]));
  const runsOn = chosen || given;
  const missing = BASES[runsOn] && !carried.includes(runsOn);
  if (missing && chosen) opts.push([chosen, BASES[chosen].name + " - not on this runner"]);
  return h("label", {}, "Base", select(ed, "spec.sandbox.base", opts, {}, true),
    missing
      ? h("p", { class: "field-error" }, "No runner this agent may run on has it. Add it on the harness's Versions tab, or choose Alpine.")
      : help(h, BASES[runsOn] ? BASES[runsOn].why : "The Linux inside the sandbox. Change it only when a tool this agent installs asks for glibc."));
}

// imageOf is the image the sandbox boots: the program's, on the base chosen.
function imageOf(ed) {
  const image = get(ed.doc, "spec.sandbox.image") || ed.ctx.limits.defaults.image;
  const base = get(ed.doc, "spec.sandbox.base") || ((ed.ctx.harnessCatalog || []).find((x) => x.name === image) || {}).base || "";
  return BASES[base] ? image + "-" + base : image;
}

// IMAGE_LABELS say what each image holds, in the words a person needs:
// the agent lives in one of them and in none of the other.
const IMAGE_LABELS = {
  "claude-code": "claude-code (with the agent)",
  base: "base (empty Linux, no agent)",
};

// harnessLabel is a harness option's face: the harness's words and the
// version the runner reports, e.g. "Claude Code 2.1.353".
function harnessLabel(name, version) {
  const words = String(name || "").split("-").map((w) => (w ? w[0].toUpperCase() + w.slice(1) : w));
  return words.join(" ") + (version ? " " + version : "");
}

// fromHarnessBox is the blue box under Basics: what the harness gives this
// agent and the one setting an agent may override. The thinking budget left
// the Model card - thinking belongs to the harness, so the box shows what the
// harness gives and lets an agent override it for itself alone.
function fromHarnessBox(ed) {
  const { h } = ed.ui;
  const name = get(ed.doc, "spec.sandbox.image") || "";
  const cat = (ed.ctx.harnessCatalog || []).find((x) => x.name === name) || null;
  const display = (cat && cat.displayName) || harnessLabel(name);
  const budget = cat && cat.thinkingTokens > 0 ? numEngine(cat.thinkingTokens) : null;
  const effort = (cat && cat.effort) || "";
  const turns = cat && cat.maxTurns > 0 ? cat.maxTurns : 0;
  const m = get(ed.doc, "spec.model") || {};
  const prov = (ed.ctx.providers || []).find((p) => sameURL(p.url, m.endpoint));
  const anthropic = Boolean(prov && prov.type === "anthropic") || /^claude/i.test(m.name || "");
  // The override hides behind a disclosure: closed while the agent takes
  // the harness's settings, open once it overrides one of them, so the box
  // reads as what the agent gets and only opens on what it changes.
  const set = (v) => v !== undefined && v !== null && String(v) !== "";
  const hasOverride = set(get(ed.doc, "spec.model.thinkingTokens"))
    || set(get(ed.doc, "spec.model.effort"))
    || set(get(ed.doc, "spec.budget.maxTurns"));
  const disclosure = h("details", { class: "override-disclosure" },
    h("summary", {}, "Override for this agent only"),
    h("div", { class: "form-stack" },
      h("div", { class: "row" },
        h("label", {}, "Effort",
          select(ed, "spec.model.effort",
            // The first option is inherit - its value is empty, never a
            // copy of the harness's level, so choosing it takes the field
            // out of the agent. Then every level the runtime names. When
            // the harness sets no level, the first option says who decides
            // instead: the agent program, with no number invented.
            [[ "", effort ? "use harness (" + effort + ")" : "not set – " + display + " decides" ],
              ...EFFORT_LEVELS.map((l) => [l, l])],
            { name: "spec.model.effort" }),
          help(h, "How hard the model works per answer.")),
        h("label", {}, "Thinking budget",
          number(ed, "spec.model.thinkingTokens", {
            min: "1024", max: "262144", step: "1",
            placeholder: budget ? "use harness (" + budget + ")" : "no cap set – " + display + " decides",
          }))),
      h("div", { class: "row" },
        h("label", {}, "Max turns",
          number(ed, "spec.budget.maxTurns", {
            min: "0", max: "1000", step: "1",
            placeholder: turns ? "use harness (" + turns + ")" : "no limit",
            softHint: (n) => (n === 1 || n === 2 ? "Few tasks finish in so few turns." : null),
          }),
          help(h, "Each tool call takes a turn, and so does the final answer: a task with two tool calls needs at least 3. 0 means no limit.")))));
  disclosure.open = hasOverride;
  return h("div", { class: "info-box" },
    h("div", { class: "info-head" },
      h("b", {}, "From the harness"),
      h("a", { href: "#/harnesses/" + encodeURIComponent(name) }, "Edit " + display + " settings")),
    h("span", {}, effort ? "Effort " + effort : "Effort: not set – " + display + " decides"),
    h("span", {}, budget ? "Thinking budget " + budget : "Thinking budget: no cap set – " + display + " decides"),
    h("span", {}, turns ? "Max turns " + turns : "Max turns: no limit"),
    disclosure,
    anthropic
      ? h("span", { class: "muted" }, "Anthropic's API decides how long Claude Code thinks; this cap does not force a fixed budget there (adaptive stays).")
      : null);
}

// imageWarning speaks when a stored agent still names the empty image:
// the dropdown no longer offers base, so the file has to move to the
// agent image before this agent can run. One plain line, not a warning
// box: the dropdown right above it already shows where it is headed.
function imageWarning(ed) {
  const { h } = ed.ui;
  const image = get(ed.doc, "spec.sandbox.image") || "";
  if (image !== "base") return null;
  return h("div", { class: "muted" }, "This agent needs the claude-code image.");
}


function task(ed) {
  const { h } = ed.ui;
  const area = h("textarea", { class: "prompt", rows: "8", placeholder: "Describe the task as you would to a colleague." });
  area.value = get(ed.doc, "spec.prompt") || "";
  area.addEventListener("input", () => {
    put(ed.doc, "spec.prompt", area.value.trim() === "" ? undefined : area.value);
    changed(ed);
  });
  return [h("label", {}, "What should the agent do?", area)];
}

// --- model ---

const sameURL = (a, b) => (a || "").replace(/\/+$/, "") === (b || "").replace(/\/+$/, "");

// providerOf is the provider the harness's model is at.
const providerOf = (ed) => {
  const m = get(ed.doc, "spec.model");
  return m ? ed.ctx.providers.find((p) => sameURL(p.url, m.endpoint)) || null : null;
};

// loadModels asks a provider for its models, once per page.
function loadModels(ed, p) {
  if (!ed.ctx.models.has(p.name)) {
    ed.ctx.models.set(p.name, ed.ui.api("POST", "/api/providers/" + encodeURIComponent(p.name) + "/models")
      .then((r) => ({ models: r.models }), (err) => ({ error: err.message })));
  }
  return ed.ctx.models.get(p.name);
}

function model(ed) {
  const { h } = ed.ui;
  const providers = ed.ctx.providers;
  const m = get(ed.doc, "spec.model");
  const current = providerOf(ed);
  // Connections switched off on the Models page are not offered (unless
  // this harness uses one already).
  const opts = [["", "The runtime's default"], ...providers.filter((p) => !p.disabled || p === current)
    .map((p) => [p.name, p.name + " (" + p.url + ")" + (p.disabled ? " — switched off" : "")])];
  let value = current ? current.name : "";
  if (m && !current) {
    opts.push(["custom", m.endpoint + " (not on the Models page)"]);
    value = "custom";
  }
  const providerSel = h("select", {}, opts.map(([v, l]) => h("option", { value: v, selected: v === value }, l)));
  providerSel.addEventListener("change", () => {
    if (providerSel.value === "custom") return;
    applyProvider(ed, providers.find((p) => p.name === providerSel.value) || null);
    changed(ed, true);
  });
  const out = [h("label", {}, "Connection", providerSel,
    providers.length === 0 ? help(h, "Add the services your models run at on the Models page to choose them here.") : help(h, "Where the model runs."))];
  if (current && current.disabled) {
    out.push(h("div", { class: "error-box" }, current.name + " is switched off on the Models page. Switch it on there, or pick another connection."));
  }
  if (!m) return out;

  // The model: one of the connection's models, or typed.
  out.push(modelPicker(ed, "spec.model.name", current, { label: "Model", required: true }));

  const e = endpointOf(m.endpoint);
  const granted = [e && "network access to " + e.host + ":" + e.port, m.credential && "the credential " + m.credential,
    get(ed.doc, "spec.permissions.network.allowPrivateNetworks") && "your own network"].filter(Boolean);
  out.push(h("div", { class: "notice-box" }, h("p", {}, "To reach it, this agent may use " + granted.join(", ") + ".")));
  if (m.endpoint.startsWith("http://")) {
    out.push(h("div", { class: "error-box" }, "Unencrypted: prompts and code" + (m.credential ? ", and the credential," : "") + " cross the network in clear text."));
  }
  out.push(h("details", {}, h("summary", {}, "More model settings (optional)"),
    h("div", { class: "form-stack" },
      h("label", {}, "Context window (tokens)", number(ed, "spec.model.contextWindow", { min: "8192", max: "1000000", step: "1", placeholder: "the runtime's guess" }),
        help(h, "Only for a model Claude Code does not know; it then assumes 200,000.")),
      modelPicker(ed, "spec.model.smallModel", current, { label: "Model for quick side tasks", empty: "The same model",
        hint: "A faster model at the same connection for summaries and titles." }),
      h("div", { class: "row" },
        // The thinking budget is not here: it belongs to the harness, and the
        // Basics card's "From the harness" box shows it and its override.
        h("label", {}, "Longest answer (tokens)", number(ed, "spec.model.maxOutputTokens", { min: "1024", max: "262144", step: "1", placeholder: "runtime default" }))))));
  return out;
}

// modelPicker chooses the model at path from the connection's models: a
// list of all of them (a text field with suggestions filters them by what
// is typed, so it showed only the current one). A model the connection
// does not offer stays, marked; "Other model…" lets one be typed, and
// without a list (no connection, or it does not answer) it is typed.
function modelPicker(ed, path, conn, { label, required = false, empty = "", hint = "" }) {
  const { h } = ed.ui;
  const OTHER = "\u0000other";
  const typed = text(ed, path, { required, placeholder: "The model's name, as the connection calls it" });
  const status = help(h, hint);
  const wrap = h("label", {}, label, typed, status);
  if (!conn) return wrap;

  const sel = h("select", { required }, h("option", { value: get(ed.doc, path) ?? "" }, "Asking " + conn.name + " for its models…"));
  sel.disabled = true;
  typed.hidden = true;
  wrap.replaceChildren(label, sel, typed, status);
  const show = (other) => {
    typed.hidden = !other;
    if (other) typed.focus();
  };
  sel.addEventListener("change", () => {
    if (sel.value === OTHER) {
      show(true);
      return;
    }
    show(false);
    typed.value = sel.value;
    put(ed.doc, path, sel.value === "" ? undefined : sel.value);
    changed(ed);
  });
  loadModels(ed, conn).then((r) => {
    const cur = get(ed.doc, path) ?? "";
    if (r.error) {
      wrap.replaceChildren(label, typed, status);
      typed.hidden = false;
      status.textContent = "Could not list " + conn.name + "'s models (" + r.error + "). Type the model's name.";
      return;
    }
    // A model the connection hides (its switch in the Models list) is not
    // in the list; a harness that uses one still works, so it stays, marked.
    const hidden = (conn.hiddenModels || []).includes(cur);
    const ids = r.models.map((x) => x.id);
    const opts = [];
    if (!required || cur === "") opts.push(h("option", { value: "" }, required ? "Choose a model…" : empty));
    if (cur !== "" && !ids.includes(cur)) opts.push(h("option", { value: cur }, cur + (hidden ? " (hidden)" : " (not offered by " + conn.name + ")")));
    opts.push(...r.models.map((x) => h("option", { value: x.id }, x.label && x.label !== x.id ? x.label + " (" + x.id + ")" : x.id)));
    opts.push(h("option", { value: OTHER }, "Other model…"));
    sel.replaceChildren(...opts);
    sel.value = cur;
    sel.disabled = false;
    if (hidden) {
      status.textContent = cur + " is hidden in the Models list. This agent keeps using it; turn its switch on there to pick it for others, or choose another model here.";
    } else if (cur !== "" && !ids.includes(cur)) {
      status.textContent = conn.name + " does not offer " + cur + ". Pick one of its " + ids.length + " models.";
      status.classList.add("warn");
    } else {
      status.textContent = hint || ids.length + " models at " + conn.name + ".";
    }
  });
  return wrap;
}

// applyProvider points the model at a provider (null: the runtime's
// default), taking back what the previous one was granted and granting
// what this one needs. The connection's own declaration - that its model
// runs in the person's own network - rides into the model with it, as it
// does when home.js builds a harness: switching to a provider without the
// declaration takes it back, because the model is a new object here.
export function applyProvider(ed, p) {
  const doc = ed.doc;
  const prev = get(doc, "spec.model");
  if (prev) {
    const e = endpointOf(prev.endpoint);
    if (e) {
      put(doc, "spec.permissions.network.egress", (get(doc, "spec.permissions.network.egress") || []).filter((r) => !(r.host === e.host && samePorts(r.ports, e.port))));
    }
    if (prev.credential) {
      put(doc, "spec.permissions.credentials", (get(doc, "spec.permissions.credentials") || []).filter((n) => n !== prev.credential));
    }
    const was = ed.ctx.providers.find((x) => sameURL(x.url, prev.endpoint));
    if (was && was.private) put(doc, "spec.permissions.network.allowPrivateNetworks", undefined);
  }
  if (!p) {
    put(doc, "spec.model", undefined);
    return;
  }
  const m = { name: (prev && prev.name) || "", endpoint: p.url };
  if (p.local) m.local = true;
  if (p.credential) {
    m.credential = p.credential;
    const creds = get(doc, "spec.permissions.credentials") || [];
    if (!creds.includes(p.credential)) put(doc, "spec.permissions.credentials", [...creds, p.credential]);
  }
  put(doc, "spec.model", m);
  const e = endpointOf(p.url);
  const rules = get(doc, "spec.permissions.network.egress") || [];
  if (e && !rules.some((r) => r.host === e.host && samePorts(r.ports, e.port))) {
    put(doc, "spec.permissions.network.egress", [...rules, e.port === 443 ? { host: e.host } : { host: e.host, ports: [e.port] }]);
  }
  if (p.private) put(doc, "spec.permissions.network.allowPrivateNetworks", true);
}

// declareLocalOnLoad adds the connection's own declaration to an agent
// saved before the form carried it: the model's endpoint names a
// connection that declares its model runs in the person's own network,
// and the spec does not say so yet. One Save then puts the file in line
// with the rating's words. It returns whether the doc changed, so the
// caller can wear the change in the save bar like any other.
export function declareLocalOnLoad(doc, providers) {
  const m = doc && doc.spec && doc.spec.model;
  if (!m || !m.endpoint || m.local) return false;
  const prov = (providers || []).find((p) => p && p.local && sameURL(p.url, m.endpoint));
  if (!prov) return false;
  m.local = true;
  return true;
}

// samePorts: a rule's ports are just port (no ports means 443).
const samePorts = (ports, port) => (ports && ports.length > 0 ? ports.length === 1 && Number(ports[0]) === port : port === 443);

// --- when it runs ---

function trigger(ed) {
  const { h } = ed.ui;
  const t = get(ed.doc, "spec.trigger") || {};
  // A cron that is refused is not in the document; it is a schedule still.
  const badCron = (ed.retyped || {})["spec.trigger.schedule"] !== undefined;
  const kind = t.schedule || badCron ? "schedule" : t.loop ? "loop" : "manual";
  const radio = (value, label) => {
    const r = h("input", { type: "radio", name: "trigger", value, checked: kind === value });
    r.addEventListener("change", () => {
      for (const k of Object.keys(ed.typed || {})) if (k.startsWith("spec.trigger.")) refused(ed, k);
      if (value === "manual") put(ed.doc, "spec.trigger", undefined);
      if (value === "schedule") put(ed.doc, "spec.trigger", { schedule: SCHEDULES[1][0] });
      if (value === "loop") put(ed.doc, "spec.trigger", { loop: { maxIterations: 5 } });
      changed(ed, true);
    });
    return h("label", { class: "check" }, r, label);
  };
  const out = [h("div", { class: "row" }, radio("manual", "When I start it"), radio("schedule", "On a schedule"), radio("loop", "Again and again until done"))];
  if (kind === "schedule") {
    const preset = h("select", {}, [...SCHEDULES.map(([v, l]) => h("option", { value: v, selected: v === t.schedule }, l)),
      h("option", { value: "custom", selected: badCron || !SCHEDULES.some(([v]) => v === t.schedule) }, "Something else…")]);
    const cron = textChecked(ed, "spec.trigger.schedule", (v) => check("spec.trigger.schedule", v),
      { placeholder: "minute hour day month weekday", required: true });
    cron.hidden = preset.value !== "custom";
    preset.addEventListener("change", () => {
      cron.hidden = preset.value !== "custom";
      if (preset.value !== "custom") {
        put(ed.doc, "spec.trigger.schedule", preset.value);
        cron.value = preset.value;
        // A preset is a valid cron, so clear any block a bad custom value left.
        if (cron.__validate) cron.__validate(); else changed(ed);
      }
    });
    out.push(h("label", {}, "How often", preset, cron, help(h, "Times are UTC. A schedule pauses itself when nobody looks after the runner for a while.")));
  }
  if (kind === "loop") {
    out.push(h("div", { class: "row" },
      h("label", {}, "At most this many runs", number(ed, "spec.trigger.loop.maxIterations", { min: "1", max: String(ed.ctx.limits.maxIterations), required: true })),
      h("label", {}, "Pause between runs", textChecked(ed, "spec.trigger.loop.interval",
        (v) => check("spec.trigger.loop.interval", v), { placeholder: "none, e.g. 10m" }))),
    help(h, "Each run starts fresh and stops when the agent says the task is done."));
  }
  return out;
}

// --- limits ---

function limits(ed) {
  const { h } = ed.ui;
  const l = ed.ctx.limits;
  return [
    h("p", { class: "muted" }, "An agent works without anyone watching. These limits stop a run as soon as one of them is reached, so a stuck or runaway agent cannot go on forever or spend too much. Empty fields use the default shown."),
    h("div", { class: "row" },
      h("label", {}, "Longest run time", select(ed, "spec.sandbox.timeout", [["", "Default (" + short(l.defaults.timeout) + ")"], ...TIMEOUTS.map((t) => [t, t])]),
        help(h, "The sandbox is switched off after this.")),
      // The pair that reads together first: how long and how much text. The
      // money limit follows, alone on the second row, and the sandbox
      // disclosure starts below at the full width.
      h("label", {}, "Most tokens", number(ed, "spec.budget.maxTokens", { min: "1", max: String(l.maxTokens), step: "1", placeholder: fmtNumber(l.defaults.maxTokens) }),
        help(h, "Text the model reads and writes, in tokens (about ¾ of a word each). Counted for every model.")),
      h("label", {}, "Most money (USD)", number(ed, "spec.budget.maxCostUSD", { min: "0.01", max: String(l.maxCostUSD), placeholder: String(l.defaults.maxCostUSD) }),
        help(h, "What the model's use may cost. Counted for models the runner has a price for (runner settings)."))),
    h("details", {}, h("summary", {}, "Size of the sandbox"),
      h("div", { class: "row" },
        h("label", {}, "CPUs", number(ed, "spec.sandbox.cpus", { min: "1", max: String(l.maxCPUs), step: "1", placeholder: String(l.defaults.cpus) }),
          help(h, "How many processor cores the sandbox gets. A runner with fewer cores than this cannot take the job.")),
        h("label", {}, "Memory", select(ed, "spec.sandbox.memoryMiB", [["", "Default (" + l.defaults.memoryMiB + " MiB)"], ...MEMORY.map((m) => [m, m >= 1024 ? m / 1024 + " GiB" : m + " MiB"])]),
          help(h, "How much memory the sandbox has. A job that needs more than this fails.")),
        h("label", {}, "Artifacts it can hand back (MiB)", number(ed, "spec.sandbox.diskMiB", { min: "256", max: String(l.maxDiskMiB), step: "1", placeholder: String(l.defaults.diskMiB) }),
          help(h, "Files the agent leaves in its work folder are returned when it finishes, up to this size.")))),
  ];
}

const short = (d) => d.replace(/(\D)0s$/, "$1").replace(/(h)0m$/, "$1");

// --- network ---

// covers: egress allows all of a policy's hosts (on their ports).
const covers = (rules, p) => p.hosts.every((x) => rules.some((r) => r.host === x.host && sameList(r.ports, x.ports)));
const sameList = (a, b) => {
  const n = (p) => [...new Set(p && p.length > 0 ? p.map(Number) : [443])].sort((x, y) => x - y).join(",");
  return n(a) === n(b);
};

// neededElsewhere: a rule something else in the harness still needs
// (its model, a credential, another attached policy).
function neededElsewhere(ed, r, except) {
  const doc = ed.doc;
  const m = endpointOf(get(doc, "spec.model.endpoint") || "");
  if (m && m.host === r.host && sameList(r.ports, [m.port])) return true;
  const granted = get(doc, "spec.permissions.credentials") || [];
  for (const c of ed.ctx.store) {
    if (granted.includes(c.name) && c.hosts.includes(r.host) && sameList(r.ports, [c.port])) return true;
  }
  const rules = get(doc, "spec.permissions.network.egress") || [];
  return ed.ctx.policies.some((p) => p.name !== except.name && covers(rules, p) && p.hosts.some((x) => x.host === r.host && sameList(r.ports, x.ports)));
}

// attachPolicy adds a policy's hosts to the egress list (and its private
// flag); detachPolicy takes back the rules that only it needed.
function attachPolicy(ed, p) {
  const next = (get(ed.doc, "spec.permissions.network.egress") || []).slice();
  for (const x of p.hosts) {
    if (!next.some((r) => r.host === x.host && sameList(r.ports, x.ports))) next.push(x.ports && x.ports.length > 0 ? { host: x.host, ports: x.ports } : { host: x.host });
  }
  put(ed.doc, "spec.permissions.network.egress", next);
  if (p.private) put(ed.doc, "spec.permissions.network.allowPrivateNetworks", true);
}

function detachPolicy(ed, p) {
  let next = (get(ed.doc, "spec.permissions.network.egress") || []).slice();
  next = next.filter((r) => !(p.hosts.some((x) => x.host === r.host && sameList(r.ports, x.ports)) && !neededElsewhere(ed, r, p)));
  put(ed.doc, "spec.permissions.network.egress", next);
}

// policyPicker is the "Add access" popover: a search box over name and
// description, the policies other harnesses already use first, then all
// of the rest by name. A hundred policies stay a hundred rows in a
// scrollable list - the form itself never grows with them. Choosing one
// re-renders the whole form, so the picker keeps no listener of its own
// that a re-render could orphan: Escape is handled by the one document
// listener the editor keeps for as long as a picker is mounted.
function policyPicker(ed) {
  const { h, set } = ed.ui;
  const rules = get(ed.doc, "spec.permissions.network.egress") || [];
  const free = ed.ctx.policies.filter((p) => !covers(rules, p));
  const query = h("input", { type: "search", placeholder: "Search by name or what it allows", "aria-label": "Search network policies", autocomplete: "off" });
  const list = h("div", { class: "picker-list" });
  const renderList = () => {
    const q = query.value.trim().toLowerCase();
    const hit = (p) => !q || p.name.toLowerCase().includes(q)
      || (p.description || "").toLowerCase().includes(q);
    // "Recently used": policies the library's other harnesses have,
    // most-used first, at most five.
    const recent = free.filter((p) => (p.usedBy || []).length > 0 && hit(p))
      .sort((a, b) => b.usedBy.length - a.usedBy.length || a.name.localeCompare(b.name))
      .slice(0, 5);
    const rest = free.filter((p) => hit(p) && !recent.includes(p)).sort((a, b) => a.name.localeCompare(b.name));
    const row = (p) => h("button", { type: "button", class: "picker-row",
      onclick: () => { attachPolicy(ed, p); changed(ed, true); } },
    h("b", {}, p.name), p.description ? h("span", { class: "muted" }, " " + p.description) : null);
    // set() skips false and null, and appends arrays one by one. The
    // open/closed decision belongs to the section around the picker:
    // a choice re-renders the form, and the section rebuilds this.
    set(list,
      recent.length > 0 && h("div", {}, h("h4", {}, "Recently used"), recent.map(row)),
      h("div", {}, h("h4", {}, "All (" + (recent.length + rest.length) + ")"),
        rest.length + recent.length === 0 ? h("p", { class: "muted" }, "Nothing matches.") : rest.map(row)));
  };
  query.addEventListener("input", renderList);
  query.addEventListener("keydown", (e) => {
    if (e.key !== "Enter") return;
    // Enter is a browser's submit inside a form; picking the first row
    // is what this search box means by it.
    e.preventDefault();
    const first = walkAll(list).find((c) => c.classList && c.classList.contains("picker-row"));
    if (first) first.click();
  });
  query.focus();
  renderList();
  return h("div", { class: "picker" }, query, list);
}

function walkAll(el, out = []) {
  for (const c of el.childNodes || []) {
    out.push(c);
    walkAll(c, out);
  }
  return out;
}

// closePicker takes the picker down, wherever it stands.
function closePicker(ed) {
  ed.pickerOpen = false;
  if (ed.pickerHost) ed.ui.set(ed.pickerHost);
  ed.pickerHost = null;
}

// PRIVATE_SUFFIXES are the name endings that only exist at home or at a
// company, exactly the parser's own list (internal/spec's privateNames,
// pinned by a Go test that reads this file): a single label is private
// too. The rating, the form and the parser must agree on what "internal"
// means, or a name can be private for one and public for another.
const PRIVATE_SUFFIXES = [".localhost", ".local", ".internal", ".lan", ".home.arpa", ".corp", ".fritz.box"];
// keepsPrivatePermission counts EVERY private row left in the egress
// list - the model's own host, a credential's, a policy's, or an added
// one - so removing an added private host never cuts the agent off from
// its own model or its policies.
export const keepsPrivatePermission = (rules) => (rules || []).some((r) => isPrivateHost(r.host));

export const isPrivateHost = (host) => {
  const h = (host || "").trim().toLowerCase();
  if (!h) return false;
  if (!h.includes(".")) return true;
  return PRIVATE_SUFFIXES.some((s) => h.endsWith(s));
};

// connectSources says where each egress rule comes from: the model, a
// credential, an attached policy, or the person who added it. Only the
// last kind may be removed here; the others say where to change them.
function connectSources(ed) {
  const { h } = ed.ui;
  const rules = get(ed.doc, "spec.permissions.network.egress") || [];
  // The model's own address is in the document: its endpoint, not a
  // provider's fetched model list, which a runner may never have seen.
  const modelHost = (() => {
    const m = get(ed.doc, "spec.model");
    const endpoint = (m && m.endpoint) || "";
    return endpoint ? endpointOf(endpoint).host : "";
  })();
  // A host may arrive as a name or as { host, ports }.
  const hostOf = (x) => (typeof x === "string" ? x : (x && x.host) || "");
  const credHosts = new Map();
  for (const n of get(ed.doc, "spec.permissions.credentials") || []) {
    const c = ed.ctx.store.find((x) => x.name === n && x.kind !== "secret");
    credHosts.set(n, ((c && c.hosts) || []).map(hostOf));
  }
  const chosenPolicies = (ed.ctx.policies || []).filter((p) => covers(rules, p));
  return rules.map((r, i) => {
    const host = (r.host || "").toLowerCase();
    let source = "added by you";
    let where = "";
    if (modelHost && host === modelHost.toLowerCase()) {
      source = "for the model";
      where = "The model's own address; change it with the model.";
    } else {
      for (const [n, hosts] of credHosts) {
        if (hosts.some((x) => x.toLowerCase() === host)) {
          source = "for credential " + n;
          where = "The credential needs it; change it with the credential.";
          break;
        }
      }
    }
    if (source === "added by you") {
      for (const p of chosenPolicies) {
        if ((p.hosts || []).some((x) => hostOf(x).toLowerCase() === host)) {
          source = "from policy " + p.name;
          where = "The policy carries it; change it on the Network page.";
          break;
        }
      }
    }
    return { rule: r, i, host, source, where, added: source === "added by you" };
  });
}

// network is the one list of where the agent may connect: every host it
// may reach, with where each comes from, and the two ways to add more.
function network(ed) {
  const { h, set } = ed.ui;
  // A model on a private host is the harness's own endpoint: without the
  // permission the agent could not reach its own model, so the form keeps
  // the permission on while such a model is chosen, and the model row
  // says so. Arbitrary private hosts still ask, once, inline.
  const modelRow = connectSources(ed).find((r) => r.source === "for the model");
  if (modelRow && isPrivateHost(modelRow.host) && get(ed.doc, "spec.permissions.network.allowPrivateNetworks") !== true) {
    put(ed.doc, "spec.permissions.network.allowPrivateNetworks", true);
  }
  const rows = connectSources(ed);
  const list = h("div", { class: "form-stack" });
  const render = () => {
    const current = connectSources(ed);
    set(list, ...current.map((row) => h("div", { class: "row rule connect-row" },
      h("span", { class: "connect-host" }, row.host,
        (row.rule.ports || []).length > 0 && h("span", { class: "muted" }, " :" + row.rule.ports.join(","))),
      isPrivateHost(row.host) && h("span", { class: "badge medium" }, "home network"),
      h("span", { class: "muted connect-source", title: row.where }, row.source),
      row.added && h("button", { type: "button", class: "connect-remove", onclick: () => {
        const next = (get(ed.doc, "spec.permissions.network.egress") || []).filter((_, j) => j !== row.i);
        put(ed.doc, "spec.permissions.network.egress", next);
        // Removing the last private host turns the permission off again.
        if (!keepsPrivatePermission(next)) put(ed.doc, "spec.permissions.network.allowPrivateNetworks", undefined);
        changed(ed, true);
        render();
      } }, "Remove"))));
    if (current.filter((r) => r.source !== "for the model").length === 0) {
      set(list, h("p", { class: "muted" }, current.length === 0
        ? "Nothing else: the agent cannot reach anything."
        : "Only the model: nothing else."));
    }
  };
  render();
  // Adding a home-network host asks, once, inline: the permission is the
  // spec's own field, so deny by default stays and explain does not move.
  const prompt = h("div", { class: "warn-box", hidden: true });
  const askPrivate = (host) => {
    if (!isPrivateHost(host)) return;
    if (get(ed.doc, "spec.permissions.network.allowPrivateNetworks") === true) return;
    set(prompt, h("div", {},
      h("p", {}, "This host is in your home network. Allow the agent to reach it?"),
      h("div", { class: "actions" },
        h("button", { type: "button", class: "primary", onclick: () => {
          put(ed.doc, "spec.permissions.network.allowPrivateNetworks", true);
          changed(ed, true);
          set(prompt);
        } }, "Allow"),
        h("button", { type: "button", onclick: () => set(prompt) }, "Cancel"))));
    prompt.hidden = false;
  };
  // "Add a host" reveals the input with its Add and Cancel: one way to
  // add, not two.
  const hostInput = h("input", { placeholder: "github.com", autocomplete: "off", "aria-label": "Host to add" });
  const hostErr = h("p", { class: "field-error", hidden: true });
  hostInput.addEventListener("change", () => askPrivate(hostInput.value));
  const addHost = () => {
    const host = hostInput.value.trim().toLowerCase();
    if (!host) return;
    // Format only, allowing a private name through so the home-network prompt
    // below can ask about it; a bad name (an IP, a stray space, no dot) is
    // refused here and never added to the list.
    const bad = checkEgressHost(host, true);
    if (bad) {
      hostErr.hidden = false;
      hostErr.textContent = bad;
      hostInput.classList.add("invalid");
      return;
    }
    hostErr.hidden = true;
    hostInput.classList.remove("invalid");
    askPrivate(host);
    const rules = get(ed.doc, "spec.permissions.network.egress") || [];
    put(ed.doc, "spec.permissions.network.egress", [...rules, { host }]);
    changed(ed, true);
    render();
  };
  const policyHost = h("div", { class: "picker-host" });
  const openPolicies = () => {
    ed.pickerOpen = true;
    ed.pickerHost = policyHost;
    set(policyHost, policyPicker(ed));
  };
  return [
    h("h2", {}, "Where it may connect"),
    list,
    prompt,
    h("div", { class: "actions connect-actions" },
      hostInput,
      h("button", { type: "button", onclick: addHost }, "Add a host"),
      h("button", { type: "button", onclick: openPolicies }, "Add a saved policy"),
      hostErr),
    policyHost,
    // The reach rules are the one thing to read before adding a host, so
    // they wear the blue info box, always shown: a disclosure hides them
    // behind a click and wears a full-width ring on the way.
    h("div", { class: "info-box" },
      h("span", {}, "Only these hosts, on these ports (443, the usual one for https, if none). Host names only, no IPs; *.example.com means all subdomains (web tools only)."),
      h("span", {}, "Database clients and ssh reach the exact hosts listed, on their ports. A host in your own network needs the home-network permission, asked for when you add it.")),
  ];
}

// --- secrets, credentials and variables ---
//
// Each part lists only what the harness has, with a Remove button, and
// offers the rest in one "Add…" list, so the page stays short however
// many secrets are stored. A set (Secrets and variables → Sets) adds all
// its members at once, through the same grant functions as a single pick.

// addPicker is the "Add…" list of the names not given yet.
// The picker and the granted row live in pickers.js, shared with the
// credentials page's sets; these wrappers keep the call sites' shape.
function addPicker(ed, label, names, onPick) {
  return addPickerUI(ed.ui, label, names, onPick);
}

function grantedRow(ed, label, onRemove, ...extra) {
  return grantedRowUI(ed.ui, label, onRemove, ...extra);
}

// grantCredential gives or takes a credential, with its hosts' egress.
function grantCredential(ed, n, on) {
  const granted = get(ed.doc, "spec.permissions.credentials") || [];
  if (on === granted.includes(n)) return;
  put(ed.doc, "spec.permissions.credentials", on ? [...granted, n] : granted.filter((x) => x !== n));
  // Its hosts must be reachable for it to be any use: allowed with it,
  // and taken back with it (unless something else needs them).
  const c = ed.ctx.store.find((x) => x.name === n && x.kind !== "secret");
  if (!c) return;
  const rules = get(ed.doc, "spec.permissions.network.egress") || [];
  if (on) {
    const add = c.hosts.filter((host) => !rules.some((r) => r.host === host && samePorts(r.ports, c.port)))
      .map((host) => (c.port === 443 ? { host } : { host, ports: [c.port] }));
    put(ed.doc, "spec.permissions.network.egress", [...rules, ...add]);
  } else {
    const model = endpointOf(get(ed.doc, "spec.model.endpoint") || "");
    put(ed.doc, "spec.permissions.network.egress", rules.filter((r) => !(c.hosts.includes(r.host) && samePorts(r.ports, c.port) &&
      !(model && model.host === r.host && model.port === c.port))));
  }
}

// grantSecret gives or takes a secret the agent reads (ADR-0020).
function grantSecret(ed, name, on) {
  const granted = get(ed.doc, "spec.permissions.secrets") || [];
  if (on === granted.some((s) => s.name === name)) return;
  put(ed.doc, "spec.permissions.secrets", on ? [...granted, { name, env: defaultEnv(name) }] : granted.filter((s) => s.name !== name));
}

// grantVariable gives or takes a variable of the Secrets and variables page.
function grantVariable(ed, n, on) {
  const next = { ...(get(ed.doc, "spec.env") || {}) };
  if (on) {
    if (Object.prototype.hasOwnProperty.call(next, n)) return;
    const v = ed.ctx.variables.find((x) => x.name === n);
    if (!v) return;
    next[n] = v.value;
  } else {
    delete next[n];
  }
  put(ed.doc, "spec.env", Object.keys(next).length > 0 ? next : undefined);
}

// applySet adds a set's members; it returns the ones it could not find.
export function applySet(ed, st) {
  const missing = [];
  for (const n of st.secrets) {
    const c = ed.ctx.store.find((x) => x.name === n);
    if (!c) missing.push(n);
    else if (c.kind === "secret") grantSecret(ed, n, true);
    else grantCredential(ed, n, true);
  }
  for (const n of st.variables) {
    if (ed.ctx.variables.some((v) => v.name === n)) grantVariable(ed, n, true);
    else missing.push(n);
  }
  return missing;
}

function setsPart(ed) {
  const { h } = ed.ui;
  const sets = ed.ctx.sets || [];
  if (sets.length === 0) {
    return [help(h, "Give several at once with a set: make one under Secrets and variables → Sets.")];
  }
  const el = h("select", { "aria-label": "Add a set" },
    h("option", { value: "" }, "Add a set…"),
    sets.map((st) => h("option", { value: st.name }, st.name + " (" + (st.secrets.length + st.variables.length) + ")")));
  el.addEventListener("change", () => {
    const st = sets.find((x) => x.name === el.value);
    if (!st) return;
    const missing = applySet(ed, st);
    changed(ed, true);
    if (missing.length > 0) ed.ui.say("Added the set " + st.name + "; not found, so not added: " + missing.join(", ") + ".");
    else ed.ui.say("Added the set " + st.name + ": every item is listed below.");
  });
  return [help(h, "A set adds each of its secrets and variables below, as if chosen one by one."), h("div", { class: "row add-pick" }, el)];
}

function credentials(ed) {
  const { h } = ed.ui;
  const granted = get(ed.doc, "spec.permissions.credentials") || [];
  const stored = new Map(ed.ctx.store.filter((c) => c.kind !== "secret").map((c) => [c.name, c]));
  const secretNames = new Set(ed.ctx.store.filter((c) => c.kind === "secret").map((c) => c.name));
  const onRunners = (ed.ctx.credentials.get(targetOf(ed.doc)) || []).filter((n) => !secretNames.has(n));
  const all = [...new Set([...stored.keys(), ...onRunners, ...granted])].sort();
  if (all.length === 0) {
    return [h("p", { class: "muted" }, "No credentials yet. Add API keys and tokens on the Secrets & variables page, then attach them here.")];
  }
  const modelCred = get(ed.doc, "spec.model.credential");
  const where = (n) => {
    const c = stored.get(n);
    if (c) return " — sent to " + c.hosts.join(", ");
    if (onRunners.includes(n)) return " — only on the runner";
    return " — not found: add it on the Secrets & variables page";
  };
  const take = (n, on) => {
    grantCredential(ed, n, on);
    changed(ed, true);
  };
  return [
    help(h, "Attached credentials are copied to the runner when the agent starts. The runner adds each one only to requests to its hosts; the agent never sees them. Their hosts must also be allowed under Internet and network."),
    ...granted.slice().sort().map((n) => grantedRow(ed, n + (n === modelCred ? " (for the model)" : "") + where(n), () => take(n, false))),
    granted.length === 0 && h("p", { class: "muted small" }, "None attached."),
    addPicker(ed, "Add a credential…", all.filter((n) => !granted.includes(n)), (n) => take(n, true)),
  ];
}

// defaultEnv suggests a variable name for a secret: DB_PASSWORD for
// db-password.
const defaultEnv = (name) => name.toUpperCase().replace(/[^A-Z0-9]+/g, "_").replace(/^([0-9])/, "_$1");

function secrets(ed) {
  const { h } = ed.ui;
  const granted = get(ed.doc, "spec.permissions.secrets") || [];
  const available = ed.ctx.store.filter((c) => c.kind === "secret").map((c) => c.name);
  const all = [...new Set([...available, ...granted.map((s) => s.name)])].sort();
  if (all.length === 0) {
    return [help(h, "Passwords, tokens or files the agent itself needs (a database password, a kubeconfig). Add them on the Secrets & variables page as \"for the agent itself\", then choose them here.")];
  }
  const set_ = (next) => {
    put(ed.doc, "spec.permissions.secrets", next);
    changed(ed, true);
  };
  clearBlocks(ed, "secret:");
  const rows = granted.slice().sort((a, b) => a.name.localeCompare(b.name)).map((g) => {
    const name = g.name;
    const as = h("select", {}, h("option", { value: "env", selected: !g.file }, "as the environment variable"), h("option", { value: "file", selected: !!g.file }, "as the file ~/"));
    const where = h("input", { autocomplete: "off", value: g.file || g.env || "", placeholder: g.file ? ".kube/config" : defaultEnv(name) });
    const live = liveText(h, where, (v) => v.trim() === ""
      ? (as.value === "file" ? "Name the file it is written to." : "Name the variable it is given as.")
      : as.value === "file" ? secretFileProblem(v) : envNameProblem(v), { onCheck: (ok) => setBlock(ed, "secret:" + name, !ok) });
    const update = () => {
      // A place that is none stays in the field with its reason and out of
      // the document; Save waits for it.
      if (!live.ok()) return;
      const v = where.value.trim();
      set_(granted.map((s) => (s.name === name ? (as.value === "file" ? { name, file: v } : { name, env: v }) : s)));
    };
    as.addEventListener("change", () => {
      where.value = as.value === "file" ? (name.includes("kube") ? ".kube/config" : name) : defaultEnv(name);
      update();
    });
    where.addEventListener("change", update);
    return grantedRow(ed, name + (available.includes(name) ? "" : " (not on the Secrets & variables page)"), () => set_(granted.filter((s) => s.name !== name)),
      h("div", { class: "row rule" }, h("label", {}, "Given", as), h("label", {}, as.value === "file" ? "File" : "Variable", where)));
  });
  return [
    help(h, "Handed to the agent when it starts. The agent can read them, unlike credentials; the console shows them as ***."),
    ...rows,
    granted.length === 0 && h("p", { class: "muted small" }, "None given."),
    addPicker(ed, "Add a secret…", all.filter((n) => !granted.some((s) => s.name === n)), (n) => {
      grantSecret(ed, n, true);
      changed(ed, true);
    }),
    granted.length > 0 && h("div", { class: "error-box" }, "The agent can read " + (granted.length === 1 ? "this secret" : "these secrets") +
      ". A misled agent could send " + (granted.length === 1 ? "it" : "them") + " to any host it may reach, so allow only the hosts it needs."),
  ];
}

// --- variables (spec.env): copies of the Secrets and variables page's ---

function variablesPart(ed) {
  const { h } = ed.ui;
  const env = get(ed.doc, "spec.env") || {};
  const kept = new Map(ed.ctx.variables.map((v) => [v.name, v.value]));
  const names = [...new Set([...kept.keys(), ...Object.keys(env)])].sort();
  if (names.length === 0) {
    return [help(h, "Values that are not secret (a region, a host name) for the agent's environment. Add them under Secrets & variables, then choose them here.")];
  }
  const has = (n) => Object.prototype.hasOwnProperty.call(env, n);
  const take = (n, on) => {
    if (on) {
      grantVariable(ed, n, true);
    } else {
      const next = { ...env };
      delete next[n];
      put(ed.doc, "spec.env", Object.keys(next).length > 0 ? next : undefined);
    }
    changed(ed, true);
  };
  const given = names.filter(has);
  return [
    help(h, "Set as environment variables for the agent. Not secret: their values become part of this agent."),
    ...given.map((n) => {
      const differs = kept.has(n) && kept.get(n) !== env[n];
      return grantedRow(ed, n + " = " + env[n] + (differs ? " (the page now says " + kept.get(n) + ")" : "") + (!kept.has(n) ? " (only in this agent)" : ""), () => take(n, false));
    }),
    given.length === 0 && h("p", { class: "muted small" }, "None given."),
    addPicker(ed, "Add a variable…", names.filter((n) => !has(n) && kept.has(n)), (n) => take(n, true)),
  ];
}

// --- tools ---

// TOOLS_SEARCH_WAIT is how long a typed prefix waits before the runner is
// asked. "curl" is five keystrokes and one question, not five.
const TOOLS_SEARCH_WAIT = 250;

// TOOL_SETS is a way to type several names at once, not a thing the harness
// keeps: choosing one adds its tools as ordinary chips, and the file stores
// the tools and nothing else, so a set can be renamed or dropped here
// without touching a single harness on disk.
//
// Every name here must exist in a repository the runner fetches from - the
// pinned mirror's main or community (ADR-0026, ADR-0027). A name that lives
// in neither makes a set that cannot be installed, so check a new name
// against both repositories' APKINDEX before adding it. These were checked
// against the real v3.24 indexes: go and npm are in community and nowhere
// else, and everything else is in main. Nothing vouches for a name per
// runner - a runner may pin only main, or an older release - so a set that
// names a package this runner cannot reach is refused when the run starts,
// which is the check that decides; that is a failure to avoid, not to rely
// on.
//
// The Tools page lists the same sets, so they are defined here once.
export const TOOL_SETS = [
  { name: "Python", tools: ["python3", "py3-pip"] },
  { name: "Node", tools: ["nodejs", "npm"] },
  { name: "Go development", tools: ["go", "git", "make"] },
  { name: "C toolchain", tools: ["gcc", "g++", "make", "musl-dev"] },
  { name: "HTTP and JSON", tools: ["curl", "jq"] },
];

// tools is the picker for spec.permissions.tools.install (ADR-0026).
//
// The names come from the runner as the owner types, because the runner is
// the only place that knows both the image's own catalog and whether its
// package mirror is answering; the Control Center relays and keeps no list
// of its own. A name may still be typed that the runner does not list: it
// is checked when the run starts, which is the check that decides, and a
// picker that hid the field would hide the failure instead.
function tools(ed) {
  const { h, set } = ed.ui;
  const image = imageOf(ed);
  const runners = runnersFor(ed, targetOf(ed.doc));
  // One runner answers for the search. They usually agree, and asking each
  // of them per keystroke would multiply the one thing the wait exists to
  // keep down.
  const source = runners[0] || null;
  // What a runner reported in its own status costs no round trip, so it is
  // the floor the search builds on - and it carries the versions the picker
  // can show beside a name.
  const offered = new Map();
  for (const r of runners) {
    for (const t of (r.status.tools || {})[image] || []) offered.set(t.split("@")[0], t);
  }

  const chosenBox = h("div", {});
  const sets = h("div", {});
  const query = h("input", { type: "search", placeholder: "Search tools to add", "aria-label": "Search tools", autocomplete: "off" });
  const list = h("div", { class: "picker-list" });
  let typed = "";
  let seq = 0; // which search is the newest; an older answer is dropped
  let timer = null;
  let answer = { names: null, mirror: "", failed: "" };
  // What the last add said it did ("tree added"), shown in the chosen
  // block: a tool that appears in a list nobody was watching needs a word
  // that it arrived (hcc-qkxf).
  let feedback = "";

  const chosenNames = () => (get(ed.doc, "spec.permissions.tools.install") || []).map((t) => t.split("@")[0]);

  const add = (name) => {
    const n = String(name || "").trim();
    if (n === "" || chosenNames().includes(n)) return;
    put(ed.doc, "spec.permissions.tools.install", [...chosenNames(), n]);
    changed(ed);
    feedback = n + " added";
    typed = "";
    query.value = "";
    render();
  };
  const drop = (name) => {
    put(ed.doc, "spec.permissions.tools.install", chosenNames().filter((n) => n !== name));
    changed(ed);
    feedback = "";
    render();
  };
  // Adding a set is adding its tools one by one, minus the ones already
  // chosen, so it never duplicates and never stores the set itself.
  const addSet = (s) => {
    const have = chosenNames();
    const next = [...have, ...s.tools.filter((t) => !have.includes(t))];
    if (next.length === have.length) return;
    put(ed.doc, "spec.permissions.tools.install", next);
    changed(ed);
    feedback = "";
    render();
  };

  const render = () => {
    const chosen = chosenNames();
    // The chosen tools are the answer to "what will this sandbox have":
    // a labelled block of rows with their own Remove buttons, not a handful
    // of chips that hide above the search (hcc-qkxf: the user added tree,
    // saved, and could not find it again).
    set(chosenBox, h("div", { class: "tool-chosen" },
      h("div", { class: "tool-chosen-head" },
        h("strong", {}, "Installed in this sandbox"),
        h("span", { class: "muted" }, " (" + chosen.length + ")")),
      feedback ? h("p", { class: "muted tool-feedback" }, feedback) : null,
      chosen.length === 0
        ? h("p", { class: "muted" }, "No tools yet. Search above or start from a set.")
        : h("ul", { class: "tool-chosen-list" }, chosen.map((n) => h("li", {},
            h("span", {}, toolLabel(offered.get(n) || n)),
            h("button", { type: "button", class: "tool-remove", "aria-label": "Remove " + n, onclick: () => drop(n) }, "Remove"))))));

    // A set whose tools are all chosen is not offered: a button that does
    // nothing when pressed is worse than one that is gone.
    const open = TOOL_SETS.filter((s) => s.tools.some((t) => !chosen.includes(t)));
    set(sets, open.length === 0 ? null
      : h("div", { class: "tool-sets" },
          h("span", { class: "muted" }, "Start from a set: "),
          // The space sits at the end of the bold run: a space at the
          // start of a flex item is trimmed, and "Python— Add" reads as
          // one word.
          open.map((s) => h("button", { type: "button", class: "chip", onclick: () => addSet(s) },
            h("b", {}, s.name), h("span", { class: "muted sep" }, "· Add")))));

    const all = answer.names || [];
    const wanted = typed.trim();
    // An exact name match comes first and is highlighted: what the person
    // typed is what they mean (hcc-qkxf). The sort is stable, so the rest
    // keep the order the runner answered in.
    const rows = [...all].sort((a, b) => (a === wanted ? -1 : b === wanted ? 1 : 0));
    // What the listing is missing, in one plain line. A mirror whose
    // repositories partly answered (ADR-0027) is not the same fact as one
    // that is not answering at all: some tools are on offer and some are
    // not, and saying either word alone would hide half of it. Nor is a
    // mirror that was never configured the same as one that is down
    // (hcc-l8zw): the first is a fact about the runner's setup, the
    // second about the network, and the fixes are different.
    const listing = answer.mirror === "partial"
      ? h("p", { class: "muted" }, "Some of this runner's package repositories did not answer, so tools they carry are missing from the list. You can still type a name; it is checked when the run starts.")
      : answer.mirror === "none"
        ? h("p", { class: "muted" }, "Only the tools this runner's own image carries are listed: this runner has no package mirror configured.")
        : answer.mirror === "untried"
          ? h("p", { class: "muted" }, "Only the tools this runner's own image carries are listed: its package mirror has not been asked yet.")
          : answer.mirror !== "" && answer.mirror !== "ok"
            ? h("p", { class: "muted" }, "Only the tools this runner's own image carries are listed: its package mirror is not answering.")
            : null;
    // A name the runner did not list can still be added, but only when the
    // listing is incomplete: with every repository answering, the names the
    // runner listed are the names that can be installed, and offering a name
    // it did not list would be offering a run that fails. When a repository
    // is down - all of them, or only community - the listing is missing
    // something, so a typed name is worth offering and the run is what checks
    // it. With no mirror configured at all a typed name can never resolve,
    // so it is not offered.
    const listed = answer.mirror === "ok";
    const free = wanted !== "" && !listed && answer.mirror !== "none" && !rows.includes(wanted) && !chosen.includes(wanted)
      ? h("button", { type: "button", class: "picker-row picker-free", onclick: () => add(wanted) },
          h("b", {}, "Add " + wanted), h("span", { class: "muted sep" }, "— checked when the run starts"))
      : null;
    // One row per name the runner answered with. A chosen tool stays
    // visible and says "added" instead of hiding: searching for a name that
    // is already installed must show it, not look like it vanished
    // (hcc-qkxf). The exact name match is highlighted and pressable first.
    const rowOf = (n) => {
      const exact = wanted !== "" && n === wanted;
      const cls = "picker-row" + (exact ? " picker-exact" : "");
      if (chosen.includes(n)) {
        return h("div", { class: cls + " picker-added", "data-tool": n },
          h("b", {}, toolLabel(offered.get(n) || n)), h("span", { class: "muted sep" }, "— added"));
      }
      return h("button", { type: "button", class: cls + " picker-add", "data-tool": n, onclick: () => add(n) },
        h("b", {}, toolLabel(offered.get(n) || n)), h("span", { class: "muted sep" }, "— Add"));
    };
    const kids = [];
    if (answer.failed) {
      kids.push(h("p", { class: "muted" }, answer.failed + " You can still type a name; it is checked when the run starts."));
    }
    if (listing) kids.push(listing);
    if (wanted === "") {
      // An empty query is not a search: the whole mirror is not the answer
      // (hcc-qkxf). The hint says what the box is for; the sets below are
      // the other way in.
      kids.push(h("p", { class: "muted" }, "Type a name to search the tools this runner can install."));
    } else {
      if (answer.names !== null && answer.names.length === 0 && answer.mirror === "none") {
        kids.push(h("p", { class: "muted" }, "The image " + image + " carries no tools, and this runner has no package mirror configured."));
      }
      if (answer.names === null && !answer.failed) {
        kids.push(h("p", { class: "muted" }, "Looking for tools..."));
      }
      // Nothing matched and there is no way to add it anyway, so saying
      // nothing would leave the owner staring at an empty box.
      if (answer.names !== null && answer.names.length === 0 && free === null) {
        kids.push(h("p", { class: "muted" }, "Nothing the runner lists matches " + wanted + "."));
      }
      for (const n of rows) kids.push(rowOf(n));
      if (free) kids.push(free);
    }
    set(list, ...kids);
  };

  const search = async () => {
    const mine = ++seq;
    if (source === null) {
      answer = { names: null, mirror: "", failed: "No runner answers for this target." };
      render();
      return;
    }
    try {
      const out = await ed.ui.api("GET", "/api/runners/" + encodeURIComponent(source.name)
        + "/tools/available?image=" + encodeURIComponent(image) + "&q=" + encodeURIComponent(typed.trim()));
      if (mine !== seq || !query.isConnected) return;
      answer = { names: out.names || [], mirror: out.mirror || "", failed: "" };
    } catch (err) {
      if (mine !== seq || !query.isConnected) return;
      answer = { names: null, mirror: "", failed: err.message || "The runner could not be reached." };
    }
    render();
  };

  query.addEventListener("input", () => {
    typed = query.value;
    feedback = "";
    clearTimeout(timer);
    timer = setTimeout(search, TOOLS_SEARCH_WAIT);
  });
  query.addEventListener("keydown", (e) => {
    if (e.key !== "Enter") return;
    // Enter is a browser's submit inside a form; adding what is typed is
    // what this search box means by it: the exact name when it is on offer
    // (hcc-qkxf), otherwise the first row the search shows.
    e.preventDefault();
    const w = typed.trim();
    // The rows that can be added: a name row or the typed-name row, never
    // one marked "added" (a class, not a tag: the view tests' DOM stub
    // keeps tags the case they were made with).
    const pressable = walkAll(list).filter((c) => c.classList && (c.classList.contains("picker-add") || c.classList.contains("picker-free")));
    const exact = w !== "" ? pressable.find((c) => c.getAttribute("data-tool") === w) : null;
    const pick = exact || pressable[0];
    if (pick) pick.click();
    else if (w !== "") add(w);
  });

  render();
  search();
  return [
    help(h, "Installed into the sandbox before the agent starts. The agent cannot install anything else."),
    h("div", { class: "picker" }, query, list),
    sets,
    chosenBox,
  ];
}

// toolLabel shows "curl@8.23.0-r0" as "curl (8.23.0)".
function toolLabel(t) {
  const [name, version] = t.split("@");
  return version ? name + " (" + version.replace(/-r\d+$/, "") + ")" : name;
}

// --- helpers and approvals ---

function approvals(ed) {
  const { h } = ed.ui;
  const required = get(ed.doc, "spec.approvals.requireFor") || [];
  const actions = [...new Set([...ed.ctx.limits.approvalActions, ...required])];
  return [
    h("p", { class: "muted" }, "The agent pauses before these and waits for you: you approve or deny on the dashboard. Without an answer it is denied after a while (30 minutes, unless the runner is set otherwise). For a scheduled run, only choose what you will be around to answer."),
    h("div", { class: "checks" }, actions.map((a) => checkbox(ed, APPROVAL_LABELS[a] || a, required.includes(a), (on) => {
      const next = on ? [...required, a] : required.filter((x) => x !== a);
      put(ed.doc, "spec.approvals.requireFor", next);
      changed(ed);
    }))),
  ];
}

// --- supervising (ADR-0023) ---

function supervising(ed) {
  const { h } = ed.ui;
  const approveOn = Boolean(get(ed.doc, "spec.supervise.approve.enabled"));
  return [
    h("h3", {}, "Being supervised"),
    help(h, "A supervisor is another agent that watches over this agent: it reads what the agent says and does, can talk to it, start and stop its runs, and — only if you allow that — answer the approvals it asks for."),
    supervisorSelect(ed),
    h("h3", {}, "Watching over others"),
    watchesLine(ed),
    help(h, "Leave this empty unless this agent is meant to watch over other agents. The agents it watches are the saved agents that name it as their supervisor and fit the same runner; they start with it."),
    h("label", {}, "Runs of its agents it may start", number(ed, "spec.supervise.maxStarts", { min: "1", max: "50", step: "1", placeholder: "leave empty for the default (5)" }),
      help(h, "How many runs of the agents it supervises one run of this agent may start in total.")),
    checkbox(ed, "It may answer its agents' approvals", approveOn, (on) => {
      put(ed.doc, "spec.supervise.approve.enabled", on || undefined);
      changed(ed, true);
    }),
    approveOn && h("label", {}, "Approvals it may answer per day", number(ed, "spec.supervise.approve.maxPerDay", { min: "1", max: "500", step: "1", placeholder: "how many in 24 hours" }),
      help(h, "A rolling day: an approval counts for 24 hours after it was given. Refusals cost nothing.")),
    approveOn && help(h, "Answering approvals means acting on traffic it only read. Keep the number small, read the conversation, and take it away on the agent's page at any time."),
  ].filter(Boolean);
}

// supervisorSelect offers the saved harnesses that could watch this one:
// never itself, never a harness that would close a cycle (it names this
// one back), and - preferred - one on the same runner; another runner's
// harness is offered but disabled, with the reason. A saved name that no
// longer exists stays selected, marked, and warned about.
function supervisorSelect(ed) {
  const { h } = ed.ui;
  const self = get(ed.doc, "metadata.name") || "";
  const selfTarget = get(ed.doc, "spec.target") || "";
  const current = get(ed.doc, "spec.supervisor") || "";
  const opts = [["", "Nobody (answers to itself)"]];
  let found = current === "";
  for (const e of ed.ctx.harnesses || []) {
    if (e.name === self || e.error) continue;
    if (e.supervisor === self) continue; // naming this one back closes a cycle
    const same = !e.target || e.target === selfTarget;
    if (e.name === current) found = true;
    opts.push([e.name, same ? e.name : e.name + " (other runner)", same ? {} : { disabled: true }]);
  }
  if (current && !found) opts.push([current, current + " (not found)"]);
  return h("div", {},
    h("label", {}, "Supervised by", select(ed, "spec.supervisor", opts.map(([v, l, a]) => [v, l, a || {}]), {}, false),
      help(h, "The agent that watches over this agent: it reads what the agent says and does, can talk to it, start and stop its runs, and — only if you allow that — answer the approvals it asks for. This agent then starts together with it and shows under it in the sidebar.")),
    current && !found && h("div", { class: "warn-box" },
      "The agent named here is not in the library any more: pick another, or it stays a name nothing answers to."));
}

// watchesLine lists, read-only, the saved harnesses that name this one as
// their supervisor.
function watchesLine(ed) {
  const { h } = ed.ui;
  const self = get(ed.doc, "metadata.name") || "";
  const watches = (ed.ctx.harnesses || []).filter((e) => e.supervisor && e.supervisor === self).map((e) => e.name);
  return watches.length === 0
    ? h("p", { class: "muted" }, "No agent names this one yet.")
    : h("p", {}, "Watches: ", watches.join(", "), ".");
}

// --- MCP servers and A2A agents ---

function advanced(ed) {
  const { h } = ed.ui;
  const l = ed.ctx.limits;
  return [
    [h("h3", {}, "Helper agents"),
      help(h, "The agent can split a big task and start helper agents for parts of it by itself; you do not talk to them. Each helper runs in its own sandbox with at most this agent's permissions and shares its limits. Leave it at 0 unless the task is large."),
      h("label", {}, "Helper agents it may start", number(ed, "spec.permissions.subagents.max", { min: "0", max: String(l.maxSubagents), step: "1", placeholder: "0 (it works alone)" }),
        // The same words the explanation uses, so the form and the summary
        // cannot drift apart.
        help(h, "0 means it works alone. A helper runs in its own sandbox, never with more than these permissions, and shares this budget."))],
    rows(ed, "Other agents (A2A)", "spec.a2a.agents", [["name", "Name", "reviewer", "", (v) => (v.trim() ? nameProblem(v) : "Give it a name.")],
      ["url", "Address (https://…)", "https://agent.example.com/a2a", "", (v) => (v.trim() ? urlProblem(v, { https: true }) : "Give its address.")]],
      "Agents it may send messages to. Their host must be allowed under Internet and network."),
  ].map((x) => h("div", { class: "form-stack" }, ...x));
}

function rows(ed, title, path, fields, note) {
  const { h } = ed.ui;
  const items = get(ed.doc, path) || [];
  const out = [h("h3", {}, title), help(h, note)];
  clearBlocks(ed, "row:" + path);
  items.forEach((item, i) => {
    const inputs = fields.map(([key, label, placeholder, kind, rule]) => {
      const el = h("input", { value: kind === "list" ? (item[key] || []).join(", ") : item[key] || "", placeholder, autocomplete: "off" });
      el.addEventListener("input", () => {
        const next = (get(ed.doc, path) || []).map((x) => ({ ...x }));
        if (kind === "list") {
          const names = el.value.split(/[\s,]+/).filter(Boolean);
          // Empty means every tool: keep the key away entirely, so the
          // YAML stays what one would type by hand.
          if (names.length === 0) delete next[i][key];
          else next[i][key] = names;
        } else {
          next[i][key] = el.value.trim();
        }
        put(ed.doc, path, next);
        changed(ed);
      });
      const box = h("label", {}, label, el);
      if (rule) {
        const live = liveText(h, el, rule, { onCheck: (ok) => setBlock(ed, "row:" + path + ":" + i + ":" + key, !ok) });
        // A row just added is empty and says nothing yet; one with something
        // in it says what is wrong right away.
        if (Object.keys(item).length > 0) live.ok();
      }
      return box;
    });
    out.push(h("div", { class: "row rule" }, ...inputs, h("button", { type: "button", onclick: () => {
      put(ed.doc, path, (get(ed.doc, path) || []).filter((_, j) => j !== i));
      changed(ed, true);
    } }, "Remove")));
  });
  out.push(h("div", { class: "actions" }, h("button", { type: "button", onclick: () => {
    put(ed.doc, path, [...items, {}]);
    changed(ed, true);
  } }, "Add")));
  return out;
}

// --- MCP servers, picked from the catalogue ---

// mcpSection is the MCP servers card: the servers the harness names, each
// with its kind, its risk and its tool list, and the picker that adds more
// by name. The harness stores references - a name, and at most the tools it
// narrows to - and the run resolves the name to the catalogue's entry, so a
// server itself is edited on the MCP servers page and picked here. A server
// the YAML defines inline stays a row that says so: it is edited in the YAML.
function mcpSection(ed) {
  const { h } = ed.ui;
  const items = get(ed.doc, "spec.mcp.servers") || [];
  const inline = items.some((it) => it.url || it.command || it.plugin);
  const out = [
    h("p", { class: "muted" }, "Services the agent may use. Pick them from your MCP servers; "
      + "a remote one also lets the agent reach its host. Choose tools to limit what it may call."),
  ];
  // Only a harness that writes a server into the YAML needs this line; the
  // others pick every server from the catalogue.
  if (inline) out.push(h("p", { class: "muted" }, "Servers written into the YAML are edited there."));
  if (items.length === 0) {
    out.push(h("p", { class: "muted" }, "No MCP servers yet."));
  } else {
    const cat = ed.ctx.mcpServers || [];
    out.push(...items.map((item, i) => mcpRow(ed, item, i, cat)));
  }
  out.push(h("div", { class: "add-line" },
    h("button", { type: "button", class: "button", onclick: () => mcpPickerDialog(ed) }, "+ Add MCP server")));
  return out;
}

function mcpRow(ed, item, i, cat) {
  const { h } = ed.ui;
  const entry = cat.find((s) => s.name === item.name);
  const inline = Boolean(item.url || item.command || item.plugin);
  const kind = inline ? "inline" : entry ? kindOf(entry) : "unknown";
  const tools = item.tools
    ? item.tools.length + (entry && entry.toolsCache ? " of " + entry.toolsCache.tools.length : "") + " tools"
    : "all tools";
  // Line one: who it is - name, kind, risk - with the tool scope at the
  // right end of the same line.
  const head = h("div", { class: "granted-line" },
    h("b", {}, item.name || "(unnamed)"),
    pill(h, kind, "mute"),
    entry ? h("span", { class: "risk " + entry.risk, title: (entry.riskWhy || []).join("; ") }, entry.risk) : null,
    h("span", { class: "muted pick-tools" }, tools));
  // Line two: what the server lets the agent reach, with the ways to act
  // on it at the right end. An inline server is edited in the YAML, so the
  // row has neither a reach line nor buttons.
  const left = [];
  const actions = [];
  if (!inline) {
    if (!entry) {
      left.push(h("span", { class: "muted" }, "not in the catalogue"));
    } else {
      const reach = [];
      if (entry.url) {
        // What picking a remote server granted: its host, under Internet
        // and network. The row says so, so the grant is visible where the
        // server is, not only on the Network card.
        reach.push("adds " + endpointOf(entry.url).host + " to what it may reach");
        if (isSSE(entry)) reach.push("SSE cannot be filtered");
      } else {
        reach.push(reachOf(entry));
      }
      left.push(h("span", { class: "muted" }, reach.join(" · ")));
      if (!isSSE(entry)) {
        actions.push(h("button", { type: "button", class: "link-button", onclick: () => mcpToolsDialog(ed, i, entry) }, "Choose tools"));
      }
    }
    actions.push(h("button", { type: "button", class: "link-button danger-link", "aria-label": "Remove " + item.name,
      onclick: () => {
        put(ed.doc, "spec.mcp.servers", (get(ed.doc, "spec.mcp.servers") || []).filter((_, j) => j !== i));
        changed(ed, true);
      } }, "Remove"));
  }
  return h("div", { class: "granted" }, head,
    left.length > 0 || actions.length > 0
      ? h("div", { class: "granted-extra" }, ...left,
        actions.length > 0 ? h("span", { class: "granted-actions" }, ...actions) : null)
      : null);
}

// reachOf is the muted reach line for a server that is not remote: where
// its tools run and, for a package, where the package is fetched from.
function reachOf(entry) {
  const from = { npx: "registry.npmjs.org", uvx: "pypi.org", pip: "pypi.org" }[entry.command];
  const args = (entry.args || []).join(" ");
  return "runs in its own sandbox" + (from && args ? " · fetches " + args + " from " + from : "");
}

// mcpPickerDialog offers the catalogue: a search over names and tools, the
// kind and risk filters, and a checkbox per server. A server the harness
// already names is marked and cannot be picked twice; a plugin no runner
// holds is marked and cannot be picked at all, because there is nowhere
// for it to run. Adding writes the reference - a name, nothing else - and
// grants what a remote server needs: its host, the grant the sentence on
// the MCP page promises.
function mcpPickerDialog(ed) {
  const { h, set, say } = ed.ui;
  const dlg = document.getElementById("dialog");
  const cat = ed.ctx.mcpServers || [];
  const runners = ed.ctx.runners || [];
  const chosen = new Set((get(ed.doc, "spec.mcp.servers") || []).map((s) => s.name));
  const picked = new Set();
  let q = "";
  let kind = "all";
  let risk = "all";
  const list = h("div", { class: "list" });
  const addBtn = h("button", { type: "button", class: "button primary", disabled: true }, "Add 0 servers");
  const sync = () => {
    addBtn.textContent = "Add " + picked.size + (picked.size === 1 ? " server" : " servers");
    addBtn.disabled = picked.size === 0;
  };
  addBtn.addEventListener("click", () => {
    const names = [...picked];
    if (names.length === 0) return;
    const servers = (get(ed.doc, "spec.mcp.servers") || []).slice();
    const hosts = [];
    for (const n of names) {
      servers.push({ name: n });
      const e = cat.find((s) => s.name === n);
      if (e && e.url && grantEgress(ed, e.url)) hosts.push(endpointOf(e.url).host);
    }
    put(ed.doc, "spec.mcp.servers", servers);
    changed(ed, true);
    dlg.close();
    say("Added " + names.join(", ") + "."
      + (hosts.length > 0 ? " Their host" + (hosts.length === 1 ? " is" : "s are") + " now allowed under Internet and network: " + hosts.join(", ") + "." : ""));
  });
  const row = (s) => {
    const used = chosen.has(s.name);
    const holder = s.plugin ? runners.find((r) => (r.plugins || []).some((p) => p.name === s.plugin)) : null;
    const missing = Boolean(s.plugin) && runners.length > 0 && !holder;
    const disabled = used || missing;
    const box = h("input", { type: "checkbox", "aria-label": "Add " + s.name });
    if (disabled) {
      box.disabled = true;
      box.setAttribute("disabled", "");
    }
    // A server the harness already names wears its checked box, switched
    // off: the box says the state, the switch says it cannot change.
    box.checked = used || picked.has(s.name);
    box.addEventListener("change", () => {
      if (box.checked) picked.add(s.name); else picked.delete(s.name);
      sync();
    });
    const note = used ? "already added"
      : missing ? "not installed on any runner"
        : s.plugin && holder ? "on " + holder.name : null;
    // One inner flex container holds the words of the row, centred on one
    // line: a baseline set from different font sizes sits at different
    // heights. The count wears pick-tools so the phone drops it first, and
    // carries the note with it ("3 tools · already added").
    const count = (s.toolsCache ? s.toolsCache.tools.length + " tools" : "not tested")
      + (note ? " · " + note : "");
    return h("label", { class: "list-row check pick-row" + (disabled ? " off" : "") }, box,
      h("span", { class: "pick-mid" },
        h("b", {}, s.name),
        h("span", { class: "muted small pick-kind" }, kindOf(s)),
        h("span", { class: "risk " + s.risk, title: (s.riskWhy || []).join("; ") }, s.risk),
        h("span", { class: "muted small pick-tools" }, count)));
  };
  const paint = () => {
    const shown = cat.filter((s) => (kind === "all" || kindOf(s) === kind)
      && (risk === "all" || s.risk === risk)
      && (!q || s.name.toLowerCase().includes(q)
        || ((s.toolsCache && s.toolsCache.tools) || []).some((t) => t.name.toLowerCase().includes(q)
          || (t.description || "").toLowerCase().includes(q))));
    set(list, shown.length > 0 ? shown.map(row) : h("p", { class: "muted" }, "No server matches."));
  };
  const search = h("input", {
    type: "search", placeholder: "Search servers…", "aria-label": "Search servers",
    oninput: () => { q = search.value.trim().toLowerCase(); paint(); },
  });
  // The filters wear the list's chip buttons, not native selects: a
  // select is as wide as its longest choice, and the person filtering a
  // catalogue expects the same controls as on the catalogue's page.
  const kindChip = filterChip(h, {
    label: "Kind:", value: "all",
    options: ["all", "Remote", "Package", "Local", "Plugin"].map((s) => ({ id: s, label: s })),
    onPick: (v) => { kind = v; paint(); },
  }).el;
  const riskChip = filterChip(h, {
    label: "Risk:", value: "all",
    options: ["all", "safe", "low", "medium", "high"].map((s) => ({ id: s, label: s })),
    onPick: (v) => { risk = v; paint(); },
  }).el;
  set(dlg,
    h("h2", {}, "Add an MCP server"),
    h("p", { class: "muted" }, "Pick the servers this agent may use. Picking a remote server also lets the agent reach its host."),
    h("div", { class: "picker-filters" }, search, kindChip, riskChip),
    list,
    h("div", { class: "actions sticky-foot" }, h("button", { type: "button", onclick: () => dlg.close() }, "Cancel"), addBtn));
  paint();
  sync();
  dlg.showModal();
}

// mcpToolsDialog narrows one server's tools: a searchable checklist with
// All and None. Every tool checked - or none narrowed at all - means the
// harness keeps no tools key, so the YAML stays what one would type by
// hand. SSE cannot be filtered, and a server no probe has answered for has
// no list yet; both say so instead of showing a checklist.
function mcpToolsDialog(ed, i, entry) {
  const { h, set } = ed.ui;
  const dlg = document.getElementById("dialog");
  const items = get(ed.doc, "spec.mcp.servers") || [];
  const item = items[i];
  const tools = (entry.toolsCache && entry.toolsCache.tools) || [];
  const kids = [h("h2", {}, "Tools for " + item.name)];
  let save = null;
  let sync = null;
  if (isSSE(entry) || isSSE(item)) {
    kids.push(h("p", { class: "muted" }, "SSE cannot be filtered: the agent may call every tool it offers."));
  } else if (tools.length === 0) {
    kids.push(h("p", { class: "muted" }, "No tool list yet: test the server on the MCP servers page and its tools will be listed here."));
  } else {
    const boxes = new Map();
    const checked = new Set(item.tools || tools.map((t) => t.name));
    const list = h("div", { class: "list" });
    sync = () => {
      save.textContent = "Save " + checked.size + " of " + tools.length;
      // An empty list is a spec error, so none checked cannot be saved.
      save.disabled = checked.size === 0;
    };
    const paint = () => {
      const q = search.value.trim().toLowerCase();
      const shown = tools.filter((t) => !q || t.name.toLowerCase().includes(q)
        || (t.description || "").toLowerCase().includes(q));
      set(list, shown.length > 0
        ? shown.map((t) => {
          const box = h("input", { type: "checkbox", "aria-label": t.name });
          box.checked = checked.has(t.name);
          box.addEventListener("change", () => {
            if (box.checked) checked.add(t.name); else checked.delete(t.name);
            sync();
          });
          boxes.set(t.name, box);
          return h("label", { class: "list-row check" }, box,
            h("span", { class: "mono", title: t.name }, t.name),
            t.description ? h("span", { class: "muted small", title: t.description }, t.description) : null);
        })
        : h("p", { class: "muted" }, "No tool matches."));
    };
    const search = h("input", {
      type: "search", placeholder: "Search tools…", "aria-label": "Search tools",
      oninput: () => paint(),
    });
    paint();
    save = h("button", {
      type: "button", class: "button primary",
      onclick: () => {
        const names = tools.map((t) => t.name).filter((n) => checked.has(n));
        const next = items.map((x) => ({ ...x }));
        if (names.length === tools.length) delete next[i].tools;
        else next[i].tools = names;
        put(ed.doc, "spec.mcp.servers", next);
        changed(ed, true);
        dlg.close();
      },
    }, "");
    kids.push(h("div", { class: "picker-filters" }, search,
      h("button", { type: "button", class: "link-button", onclick: () => {
        for (const t of tools) checked.add(t.name);
        paint();
        sync();
      } }, "All"),
      h("button", { type: "button", class: "link-button", onclick: () => {
        checked.clear();
        paint();
        sync();
      } }, "None")));
    kids.push(list);
  }
  set(dlg, ...kids,
    h("div", { class: "actions" },
      h("button", { type: "button", onclick: () => dlg.close() }, "Cancel"),
      save || null));
  if (save) sync();
  dlg.showModal();
}

// grantEgress adds a remote server's host to the harness's egress
// allowlist: the grant the sentence on the MCP page promises when a
// server is picked here. It says whether a rule was added.
function grantEgress(ed, url) {
  const e = endpointOf(url);
  if (!e) return false;
  const rules = get(ed.doc, "spec.permissions.network.egress") || [];
  if (rules.some((r) => r.host === e.host && samePorts(r.ports, e.port))) return false;
  put(ed.doc, "spec.permissions.network.egress", [...rules, e.port === 443 ? { host: e.host } : { host: e.host, ports: [e.port] }]);
  return true;
}
