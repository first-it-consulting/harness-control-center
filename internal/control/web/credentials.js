// Secrets and variables (ADR-0019, ADR-0020): reusable configuration kept
// here and given to agents. Secrets are write-only and copied to a runner
// only when an agent that uses them starts; the agent reads them, or (for
// API keys) never sees them because the runner adds them to its requests.
// Variables are not secret and shown as plain text. Sets bundle the two
// that are given together.
//
// The page wears the system's list: the head with the add button of the
// open tab, a strip of numbers, and one table per tab - secrets, variables,
// sets - each row's Edit and Remove in its dots. Below the secrets a card
// lists the secrets a runner holds but this Control Center does not.

import { addPicker, grantedRow } from "./pickers.js";
import { dot, listTable, rowMenu, statRow, tabs } from "./components.js";
import { allOk, liveText, numBox } from "./numbox.js";
import { envNameProblem, headerProblem, hostListProblem, nameProblem } from "./textrules.js";

const LEAD = "Reusable configuration your agents pick up by name: a secret is write-only and a runner gets one only when an agent that uses it starts there; a variable is plain text, for data that is not sensitive.";

// The head's button and the tabs' ids, in the tabs' order.
const TABS = [{ id: "secrets", label: "Secrets" }, { id: "variables", label: "Variables" }, { id: "sets", label: "Sets" }];
const NEW_LABEL = { secrets: "+ New secret", variables: "+ New variable", sets: "+ New set" };

// Presets for secrets the runner adds to web requests.
const PRESETS = [
  { id: "anthropic", label: "Anthropic API key", hosts: "api.anthropic.com", scheme: "https", port: 443, header: "x-api-key", prefix: "" },
  { id: "github", label: "GitHub token (GitHub API)", hosts: "api.github.com", scheme: "https", port: 443, header: "Authorization", prefix: "Bearer " },
  { id: "gitlab", label: "GitLab token (GitLab API)", hosts: "gitlab.com", scheme: "https", port: 443, header: "PRIVATE-TOKEN", prefix: "" },
  { id: "bearer", label: "API token sent as \"Authorization: Bearer …\" (OpenAI, OpenRouter, LiteLLM…)", hosts: "", scheme: "https", port: 443, header: "Authorization", prefix: "Bearer " },
  { id: "local", label: "Model server in your network (oMLX, Ollama, LM Studio…)", hosts: "", scheme: "http", port: 4000, header: "x-api-key", prefix: "" },
  { id: "custom", label: "Something else (my own header)", hosts: "", scheme: "https", port: 443, header: "", prefix: "" },
];

// ago says how long ago a time was, in words.
function ago(t) {
  if (!t) return "";
  const s = Math.max(0, Math.round((Date.now() - new Date(t).getTime()) / 1000));
  const units = [[31536000, "year"], [2592000, "month"], [86400, "day"], [3600, "hour"], [60, "minute"]];
  for (const [n, name] of units) {
    if (s >= n) {
      const k = Math.floor(s / n);
      return k + " " + name + (k > 1 ? "s" : "") + " ago";
    }
  }
  return "just now";
}

export async function credentialsView(ui, tab) {
  const { h, set, show } = ui;
  const page = { ui, tab: TABS.some((t) => t.id === tab) ? tab : "secrets", secrets: [], variables: [], sets: [] };
  const stats = h("div", {});
  const tabBar = h("div", {});
  const headBtn = h("button", { class: "primary", onclick: () => newFor(page) });

  const secretsTable = listTable(h, {
    searchPlaceholder: "Search secrets…",
    columns: [
      { key: "name", label: "Secret", render: (c) => h("b", {}, c.name) },
      { key: "used", label: "Used as", cls: "col-used", render: (c) => (c.kind === "secret"
        ? "The agent reads it"
        : h("span", {}, "Added to requests to " + c.hosts.join(", "),
          c.scheme === "http" ? h("span", { class: "risk-tag" }, "unencrypted") : null)) },
      // The runner list is a list, not a value: stacked on a phone it wears
      // the label above and the full width under it.
      { key: "runners", label: "On runners", cls: "detail", render: (c) => copyCell(page, c) },
      { key: "updated", label: "Updated", cls: "nowrap", render: (c) => ago(c.updated) },
      { key: "act", label: "", cls: "col-act cell-act", render: (c) => rowMenu(h, c.name, [
        { label: "Edit", icon: "pencil", fn: () => editSecret(page, c) },
        { label: "Remove", icon: "trash", danger: true, fn: () => removeSecret(page, c) },
      ]) },
    ],
    rows: [],
    filters: [
      { id: "kind", label: "Kind:", value: "all",
        options: [{ id: "all", label: "all" }, { id: "reads", label: "agent reads" }, { id: "web", label: "web requests" }],
        match: (c, v) => v === "all" || (v === "reads" ? c.kind === "secret" : c.kind === "web") },
    ],
    empty: "No secret matches.",
    none: "No secrets yet.",
  });
  // The secrets a runner holds but this page does not, filled once the
  // runners have answered; empty until then, and then nothing at all.
  const runnerBox = h("div", { class: "runner-box" });
  const variablesTable = listTable(h, {
    searchPlaceholder: "Search variables…",
    columns: [
      { key: "name", label: "Variable", render: (v) => h("b", {}, v.name) },
      { key: "value", label: "Value", render: (v) => h("span", { class: "mono" }, v.value) },
      { key: "updated", label: "Updated", cls: "nowrap", render: (v) => ago(v.updated) },
      { key: "act", label: "", cls: "col-act cell-act", render: (v) => rowMenu(h, v.name, [
        { label: "Edit", icon: "pencil", fn: () => editVariable(page, v) },
        { label: "Remove", icon: "trash", danger: true, fn: () => removeVariable(page, v) },
      ]) },
    ],
    rows: [],
    empty: "No variable matches.",
    none: "No variables yet.",
  });
  const setsTable = listTable(h, {
    searchPlaceholder: "Search sets…",
    columns: [
      { key: "name", label: "Set", render: (s) => h("b", {}, s.name) },
      { key: "members", label: "Members", render: (s) => setSummary(s) },
      { key: "updated", label: "Updated", cls: "nowrap", render: (s) => ago(s.updated) },
      { key: "act", label: "", cls: "col-act cell-act", render: (s) => rowMenu(h, s.name, [
        { label: "Edit", icon: "pencil", fn: () => editSet(page, s) },
        { label: "Remove", icon: "trash", danger: true, fn: () => removeSet(page, s) },
      ]) },
    ],
    rows: [],
    empty: "No set matches.",
    none: "No sets yet.",
  });
  const panels = {
    // The legend under the secrets table says what the two chip shapes mean,
    // so the column needs no second pill to explain itself.
    secrets: h("div", {}, secretsTable.el,
      h("p", { class: "muted small" }, dot(h, "g"), " current copy · ",
        h("span", { class: "text-warn" }, "older version"), " (amber): copy now updates it"),
      runnerBox),
    variables: h("div", {}, variablesTable.el),
    sets: h("div", {},
      h("p", { class: "muted" }, "Choosing a set in an agent adds each of its secrets and variables to that agent, one by one, as if chosen singly. The agent lists every one of them, and changing a set later does not change agents that already have its members."),
      setsTable.el),
  };
  // The tab follows the hash and the head's button follows the tab, so the
  // add button always adds what the open table lists.
  const pick = (id) => {
    page.tab = id;
    set(tabBar, tabs(h, TABS, page.tab, pick));
    panels.secrets.hidden = id !== "secrets";
    panels.variables.hidden = id !== "variables";
    panels.sets.hidden = id !== "sets";
    set(headBtn, NEW_LABEL[id]);
    history.replaceState(null, "", "#/credentials/" + id);
  };
  show(h("section", { class: "credentials-root" },
    h("div", { class: "head head-side" },
      h("div", {}, h("h1", {}, "Secrets & variables"), h("p", { class: "muted" }, LEAD)),
      headBtn),
    stats, tabBar, panels.secrets, panels.variables, panels.sets));
  pick(page.tab);

  function newFor(p) {
    if (p.tab === "secrets") editSecret(p, null);
    else if (p.tab === "variables") editVariable(p, null);
    else editSet(p, null);
  }

  // The strip of numbers: how many of each there are, and the one fact a
  // newcomer needs about each - a secret cannot be read back, a variable is
  // plain text, a set is given in one step.
  function paintStats() {
    set(stats, statRow(h, [
      { label: "Secrets", value: String(page.secrets.length),
        sub: page.secrets.length === 0 ? "none yet" : "write-only, never shown again" },
      { label: "Variables", value: String(page.variables.length),
        sub: page.variables.length === 0 ? "none yet" : "shown as plain text" },
      { label: "Sets", value: String(page.sets.length),
        sub: page.sets.length === 0 ? "none yet" : "members given in one step" },
    ]));
  }

  page.render = () => {
    paintStats();
    secretsTable.setRows(page.secrets);
    variablesTable.setRows(page.variables);
    setsTable.setRows(page.sets);
    runnerBox.replaceChildren();
    runnerOnly(page).then((el) => { if (el) runnerBox.append(el); });
  };
  page.reload = async () => {
    try {
      const [c, v, st] = await Promise.all([ui.api("GET", "/api/credentials"), ui.api("GET", "/api/variables"), ui.api("GET", "/api/sets")]);
      page.secrets = c.credentials;
      page.variables = v.variables;
      page.sets = st.sets;
    } catch (err) {
      ui.fail(err);
      return;
    }
    page.render();
  };
  await page.reload();
}

// copyCell lists the runner copies of a secret as one chip each: the current
// copy is the runner's name with a green dot in front and its state in the
// title; an older copy is an amber chip that names the gap, followed by the
// button that brings it up to date now. A chip never breaks inside, so a
// wrapped cell keeps each copy whole.
function copyCell(page, c) {
  const { h } = page.ui;
  const entries = Object.entries(c.runners).sort();
  if (entries.length === 0) return h("span", { class: "muted" }, "none yet");
  const box = h("div", { class: "run-copies" });
  for (const [r, state] of entries) {
    if (state === "current") {
      box.append(h("span", { class: "run-copy", title: r + ": current copy", "aria-label": r + ": current copy" },
        dot(h, "g"), r));
    } else {
      box.append(h("span", { class: "run-copy pill warn" }, r + " · older version"));
      box.append(h("button", { class: "link-button", onclick: () => copyNow(page, c, r) }, "copy now"));
    }
  }
  return box;
}

// dialogForm is the page's shared form dialog: the fields, the problem
// box, and the buttons. submit(problem) answers false to keep the dialog
// open (a retry, a password), anything else closes it; a throw wears its
// message in the problem box. Exported for the MCP servers page.
export function dialogForm(ui, title, fields, submit, submitLabel = "Save") {
  const { h, set } = ui;
  const dialog = document.getElementById("dialog");
  const problem = h("div", {});
  const form = h("form", { method: "dialog", onsubmit: async (ev) => {
    ev.preventDefault();
    set(problem);
    try {
      if (await submit(problem) !== false) dialog.close();
    } catch (err) {
      set(problem, h("div", { class: "error-box" }, err.message));
    }
  } },
  h("h1", {}, title), h("div", { class: "form-stack" }, ...fields), problem,
  h("div", { class: "actions" }, h("button", { class: "primary" }, submitLabel), h("button", { type: "button", onclick: () => dialog.close() }, "Cancel")));
  set(dialog, form);
  dialog.showModal();
}

const help = (h, t) => h("span", { class: "muted note" }, t);

function editSecret(page, existing, onAdded) {
  const { ui } = page;
  const { h, api, say } = ui;
  const name = h("input", { required: true, pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?", placeholder: "db-password", autocomplete: "off" });
  const value = h("textarea", { rows: "5", spellcheck: "false", autocomplete: "off",
    placeholder: existing ? "Leave empty to keep the current value" : "The secret: a password, a token, or a whole file (e.g. a kubeconfig)" });
  const reads = h("input", { type: "radio", name: "use", value: "secret" });
  const requests = h("input", { type: "radio", name: "use", value: "web" });
  // How a web secret is added to requests.
  const preset = h("select", {}, PRESETS.map((p) => h("option", { value: p.id }, p.label)));
  const hosts = h("input", { placeholder: "api.anthropic.com", autocomplete: "off" });
  const scheme = h("select", {}, h("option", { value: "https" }, "https (encrypted)"), h("option", { value: "http" }, "http (unencrypted)"));
  const portBox = numBox(h, { min: 1, max: 65535 }, "");
  const port = portBox.el;
  const header = h("input", { placeholder: "x-api-key", autocomplete: "off" });
  const prefix = h("input", { placeholder: "e.g. Bearer (with the space)", autocomplete: "off" });
  const web = h("div", { class: "form-stack nested" },
    h("label", {}, "Kind of key", preset),
    h("label", {}, "Only to these hosts", hosts, help(h, "Exact host names, separated by commas. It is never sent anywhere else.")),
    h("div", { class: "row" }, h("label", {}, "Connection", scheme), h("label", {}, "Port", port, portBox.err)),
    h("div", { class: "row" }, h("label", {}, "Header", header), h("label", {}, "Before the value", prefix)));
  const toWeb = () => requests.checked;
  const checks = [liveText(h, name, nameProblem), liveText(h, hosts, hostListProblem, { when: toWeb }),
    liveText(h, header, headerProblem, { when: toWeb })];
  const warn = h("div", { class: "warn-box" }, "The agent can read this secret, and a misled agent could send it to any host its agent may reach. Prefer a token that can do little.");
  const fill = (p) => {
    hosts.value = p.hosts;
    scheme.value = p.scheme;
    port.value = String(p.port);
    header.value = p.header;
    prefix.value = p.prefix;
  };
  preset.addEventListener("change", () => fill(PRESETS.find((p) => p.id === preset.value)));
  const sync = () => {
    web.hidden = !requests.checked;
    warn.hidden = !reads.checked;
    for (const el of [hosts, port, header]) el.required = requests.checked;
  };
  reads.addEventListener("change", sync);
  requests.addEventListener("change", sync);
  if (existing) {
    name.value = existing.name;
    name.disabled = true;
    if (existing.kind === "secret") {
      reads.checked = true;
      fill(PRESETS[0]);
    } else {
      requests.checked = true;
      preset.value = "custom";
      fill({ hosts: existing.hosts.join(", "), scheme: existing.scheme, port: existing.port, header: existing.header, prefix: existing.prefix || "" });
    }
  } else {
    value.required = true;
    reads.checked = true;
    fill(PRESETS[0]);
  }
  sync();
  dialogForm(ui, existing ? "Update secret " + existing.name : "New secret", [
    h("label", {}, "Name", name, help(h, "Lowercase letters, digits and '-'. Agents pick it by this name.")),
    h("label", {}, "Secret", value),
    h("fieldset", { class: "choice" }, h("legend", {}, "How agents use it"),
      h("label", { class: "check" }, reads, "The agent reads it: as an environment variable or a file, chosen in each agent"),
      h("label", { class: "check" }, requests, "Only add it to web requests to certain hosts: the agent never sees it (best for API keys)")),
    web, warn,
  ], async () => {
    const kindChanged = existing && (existing.kind === "secret") !== reads.checked;
    if (kindChanged && value.value === "") throw new Error("Changing how it is used needs the secret again: enter it above.");
    // Every field says why under itself; the dialog stays open.
    if ([allOk(checks), reads.checked || portBox.ok()].includes(false)) return false;
    const body = reads.checked
      ? { kind: "secret", hosts: [], scheme: "", port: 0, header: "" }
      : { hosts: hosts.value.split(/[\s,]+/).filter(Boolean), scheme: scheme.value, port: portBox.value(), header: header.value.trim(), prefix: prefix.value };
    if (value.value !== "") body.secret = value.value;
    try {
      await api("PUT", "/api/credentials/" + encodeURIComponent(name.value), body);
    } finally {
      value.value = "";
    }
    say((existing ? "Updated " : "Added ") + name.value + ".");
    if (onAdded) {
      // The caller owns the dialog from here: it remounts or closes it
      // (the MCP add dialog comes back over this one, with the new name
      // chosen). Returning false keeps dialogForm's own close from
      // firing first and taking the caller's dialog with it.
      onAdded(name.value);
      return false;
    }
    page.reload();
  }, existing ? "Update secret" : "Add secret");
}

// newCredentialDialog opens the secrets dialog for a new secret from
// another page - the MCP add dialog offers "+ New credential…" - and
// hands the new name back. The dialog stays open until the caller's
// onAdded says what becomes of it.
export function newCredentialDialog(ui, onAdded) {
  editSecret({ ui, reload: () => {} }, null, onAdded);
}

function removeSecret(page, c) {
  const { ui } = page;
  const { h, api, say } = ui;
  const runners = Object.keys(c.runners);
  dialogForm(ui, "Remove secret " + c.name + "?", [
    h("p", {}, "Agents that use " + c.name + " can no longer get it."),
    runners.length > 0 && h("p", { class: "muted" }, "The copies on " + runners.join(", ") + " stay until you remove them there (listed under \"Only on a runner\")."),
  ], async () => {
    await api("DELETE", "/api/credentials/" + encodeURIComponent(c.name));
    say("Removed " + c.name + ".");
    page.reload();
  }, "Remove");
}

// passwordBox is the sudo password's box: hidden until a runner answers
// 403 needPassword, then it asks and takes the password once. Exported
// for the MCP servers page's Test button, which reuses the same dialog
// the secret copies wear.
export function passwordBox(ui, host) {
  const { h } = ui;
  const input = h("input", { type: "password", autocomplete: "off" });
  // The message paragraph is kept by reference rather than found again
  // with a query: the page's own test stub knows only class selectors.
  const msg = h("p", {});
  const box = h("div", { class: "notice-box", hidden: true }, msg, h("label", {}, "Your password on " + (host || "the runner"), input));
  return {
    box,
    ask(msgText) {
      box.hidden = false;
      msg.textContent = msgText + ". It is used for this change only and is not stored.";
      input.focus();
    },
    take() {
      const v = box.hidden || input.value === "" ? undefined : input.value;
      input.value = "";
      return v;
    },
  };
}

// copyNow copies a changed secret to a runner now (e.g. for its
// schedules), asking for sudo's password if its host wants it.
function copyNow(page, c, runner) {
  const { ui } = page;
  const { h, api, say } = ui;
  const pw = passwordBox(ui, runner);
  dialogForm(ui, "Copy " + c.name + " to " + runner + "?", [
    h("p", {}, runner + " has an older version. Agents copy it anyway when they start; this does it now, e.g. for its schedules."),
    pw.box,
  ], async () => {
    const body = { runner };
    const p = pw.take();
    if (p !== undefined) body.sudoPassword = p;
    try {
      await api("POST", "/api/credentials/" + encodeURIComponent(c.name) + "/copy", body);
    } catch (err) {
      if (err.data && err.data.needPassword) {
        pw.ask(err.message);
        return false;
      }
      throw err;
    }
    say("Copied " + c.name + " to " + runner + ".");
    page.reload();
  }, "Copy");
}

// runnerOnly lists secrets a runner has but this Control Center does not
// keep (added on the runner before), as a card under the secrets table.
async function runnerOnly(page) {
  const { ui } = page;
  const { h, api } = ui;
  const kept = new Set(page.secrets.map((c) => c.name));
  let runners;
  try {
    runners = await api("GET", "/api/runners?status=false");
  } catch {
    return null;
  }
  const found = [];
  await Promise.all(runners.map((r) => api("GET", "/api/runners/" + encodeURIComponent(r.name) + "/credentials")
    .then((l) => l.credentials.filter((c) => !kept.has(c.name)).forEach((c) => found.push({ runner: r, c })))
    .catch(() => {})));
  if (found.length === 0) return null;
  found.sort((a, b) => (a.runner.name + a.c.name).localeCompare(b.runner.name + b.c.name));
  return h("div", { class: "card" },
    h("div", { class: "card-head" }, h("h2", {}, "Only on a runner")),
    h("p", { class: "muted" }, "Added on a runner before. Agents there can still use them. To keep one here instead, add a secret with the same name and its value; it then replaces the runner's copy."),
    found.map(({ runner, c }) => h("div", { class: "list-row" },
      h("div", { class: "list-main" }, h("strong", {}, c.name),
        h("div", { class: "muted small" }, "on " + runner.name + (c.hosts.length > 0 ? ", for " + c.hosts.join(", ") : ""))),
      h("div", { class: "actions" }, h("button", { class: "button", onclick: () => removeFromRunner(page, runner, c) }, "Remove from " + runner.name)))));
}

function removeFromRunner(page, runner, c) {
  const { ui } = page;
  const { h, api, say } = ui;
  const pw = passwordBox(ui, runner.ssh);
  dialogForm(ui, "Remove " + c.name + " from " + runner.name + "?", [
    h("p", {}, "Agents on " + runner.name + " that use it will be refused until it is there again."),
    pw.box,
  ], async () => {
    const body = {};
    const p = pw.take();
    if (p !== undefined) body.sudoPassword = p;
    try {
      await api("DELETE", "/api/runners/" + encodeURIComponent(runner.name) + "/credentials/" + encodeURIComponent(c.name), body);
    } catch (err) {
      if (err.data && err.data.needPassword) {
        pw.ask(err.message);
        return false;
      }
      throw err;
    }
    say("Removed " + c.name + " from " + runner.name + ".");
    page.reload();
  }, "Remove");
}

function editVariable(page, existing) {
  const { ui } = page;
  const { h, api, say } = ui;
  const name = h("input", { required: true, pattern: "[A-Za-z_][A-Za-z0-9_]{0,63}", placeholder: "DB_HOST", autocomplete: "off" });
  const value = h("textarea", { rows: "3", spellcheck: "false", placeholder: "db.lan" });
  if (existing) {
    name.value = existing.name;
    name.disabled = true;
    value.value = existing.value;
  }
  const check = liveText(h, name, envNameProblem);
  dialogForm(ui, existing ? "Update variable " + existing.name : "New variable", [
    h("label", {}, "Name", name, help(h, "As the agent sees it: letters, digits and _, e.g. DB_HOST.")),
    h("label", {}, "Value", value, help(h, "Not secret: shown here and in every agent that uses it. Use a secret for passwords and tokens.")),
  ], async () => {
    if (!existing && !check.ok()) return false;
    await api("PUT", "/api/variables/" + encodeURIComponent(name.value), { value: value.value });
    say((existing ? "Updated " : "Added ") + name.value + ".");
    page.reload();
  }, existing ? "Update variable" : "Add variable");
}

function removeVariable(page, v) {
  const { ui } = page;
  const { h, api, say } = ui;
  dialogForm(ui, "Remove variable " + v.name + "?", [
    h("p", {}, "Agents that use it keep their copy until you change them."),
  ], async () => {
    await api("DELETE", "/api/variables/" + encodeURIComponent(v.name));
    say("Removed " + v.name + ".");
    page.reload();
  }, "Remove");
}

// --- sets: a picking aid for agents ---

// setSummary lists a set's members in one line. Exported for its test.
export function setSummary(st) {
  const parts = [];
  if (st.secrets.length > 0) parts.push((st.secrets.length === 1 ? "Secret: " : "Secrets: ") + st.secrets.join(", "));
  if (st.variables.length > 0) parts.push((st.variables.length === 1 ? "Variable: " : "Variables: ") + st.variables.join(", "));
  return parts.join(" · ");
}

// editSet is exported for its test: the set dialog's pickers and its
// password-manager opt-out are pinned there, not here.
export function editSet(page, existing) {
  const { ui } = page;
  const { h, api, say } = ui;
  const name = h("input", {
    required: true,
    pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?",
    placeholder: "homelab",
    autocomplete: "off",
    // Password managers offer to fill a set name; it is not a password.
    "data-1p-ignore": "",
    "data-lpignore": "",
  });
  if (existing) {
    name.value = existing.name;
    name.disabled = true;
  }
  // Members that are gone from this page stay offered, so saving keeps them.
  const secretNames = [...new Set([...page.secrets.map((c) => c.name), ...(existing ? existing.secrets : [])])].sort();
  const variableNames = [...new Set([...page.variables.map((v) => v.name), ...(existing ? existing.variables : [])])].sort();
  const kindOf = new Map(page.secrets.map((c) => [c.name, c.kind === "secret" ? "the agent reads it" : "added to web requests"]));
  const secrets = existing ? [...existing.secrets] : [];
  const variables = existing ? [...existing.variables] : [];
  const secretBlock = h("fieldset", { class: "choice" });
  const variableBlock = h("fieldset", { class: "choice" });
  // Chosen members are rows with a Remove, and one picker per kind offers
  // only what is not chosen yet: a checkbox per secret did not scale past
  // a handful.
  const renderBlock = (block, legend, names, chosen, kind, addLabel) => {
    const kids = [h("legend", {}, legend)];
    if (names.length === 0) {
      kids.push(help(h, "No " + legend.toLowerCase() + " yet."));
    } else {
      for (const n of chosen) {
        const kindText = kind ? kind(n) : "";
        kids.push(grantedRow(ui, kindText ? n + " — " + kindText : n, () => {
          chosen.splice(chosen.indexOf(n), 1);
          renderSecrets();
          renderVariables();
        }));
      }
      const picker = addPicker(ui, addLabel, names.filter((x) => !chosen.includes(x)), (picked) => {
        chosen.push(picked);
        renderSecrets();
        renderVariables();
      }, addLabel === "Add a secret…" ? "Filter secrets…" : "Filter variables…");
      if (picker) kids.push(picker);
    }
    block.replaceChildren(...kids);
  };
  const renderSecrets = () => renderBlock(secretBlock, "Secrets", secretNames, secrets,
    (n) => kindOf.get(n) || "not on this page", "Add a secret…");
  const renderVariables = () => renderBlock(variableBlock, "Variables", variableNames, variables,
    null, "Add a variable…");
  renderSecrets();
  renderVariables();
  dialogForm(ui, existing ? "Update set " + existing.name : "New set", [
    h("label", {}, "Name", name, help(h, "Lowercase letters, digits and '-', e.g. homelab.")),
    secretBlock,
    variableBlock,
  ], async () => {
    const body = { secrets: secrets.slice(), variables: variables.slice() };
    if (body.secrets.length + body.variables.length === 0) throw new Error("Choose at least one secret or variable.");
    await api("PUT", "/api/sets/" + encodeURIComponent(name.value), body);
    say((existing ? "Updated " : "Added ") + "the set " + name.value + ".");
    page.reload();
  }, existing ? "Update set" : "Add set");
}

function removeSet(page, st) {
  const { ui } = page;
  const { h, api, say } = ui;
  dialogForm(ui, "Remove set " + st.name + "?", [
    h("p", {}, "Its secrets and variables stay, and so do agents that were given them."),
  ], async () => {
    await api("DELETE", "/api/sets/" + encodeURIComponent(st.name));
    say("Removed the set " + st.name + ".");
    page.reload();
  }, "Remove");
}