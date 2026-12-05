import { ask } from "./ask.js";
// Connections: the services models run at (Anthropic, Ollama, oMLX,
// LiteLLM …), laid out like Open WebUI's Connections. A harness picks a
// connection and then one of its models (harness form); here they are
// added, checked, and turned on or off. A connection's key is typed right in its dialog
// and kept as a secret that goes only to that connection's address; the
// agent never sees it. Claude Code speaks Anthropic's Messages API, so a
// connection must offer it.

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

export async function modelsView(ui) {
  const { h, api, set, show, fail } = ui;
  const page = { ui, providers: [], credentials: [] };
  const connections = h("section", { class: "card" });
  show(
    h("div", { class: "head" }, h("div", {}, h("h1", {}, "Connections"),
      h("p", { class: "muted" }, "The services your agents' models run at. A harness picks one of them and then one of its models. The agent (Claude Code) talks Anthropic's Messages API: Anthropic, Ollama, oMLX, LiteLLM, LM Studio and OpenRouter offer it."))),
    connections);
  page.render = () => {
    set(connections,
      h("div", { class: "card-head" }, h("h2", {}, "Connections"),
        h("button", { class: "icon-button", title: "Add a connection", "aria-label": "Add a connection", onclick: () => editConnection(page, -1) }, "+")),
      page.providers.length === 0
        ? h("p", { class: "muted" }, "No connections yet. Add the service your models run at with +.")
        : h("div", { class: "list" }, page.providers.map((p, i) => connectionRow(page, p, i))));
  };
  page.reload = async () => {
    try {
      const [pv, creds] = await Promise.all([api("GET", "/api/providers"), api("GET", "/api/credentials").catch(() => ({ credentials: [] }))]);
      page.providers = pv.providers;
      page.credentials = creds.credentials;
    } catch (err) {
      fail(err);
      return;
    }
    page.render();
  };
  await page.reload();
}

function toggle(ui, on, onChange, label) {
  const { h } = ui;
  const box = h("input", { type: "checkbox", class: "switch", checked: on, "aria-label": label });
  box.addEventListener("change", () => onChange(box.checked));
  return box;
}

function connectionRow(page, p, index) {
  const { h, badge } = page.ui;
  const t = typeOf(p.type);
  return h("div", { class: "list-row" + (p.disabled ? " off" : "") },
    h("div", { class: "list-main" },
      h("div", { class: "mono" }, p.url),
      h("div", { class: "muted small" }, [p.name, t.label, p.private ? "in your network" : null, p.credential ? "key: " + p.credential : "no key",
        p.usedBy.length > 0 ? "used by " + p.usedBy.length + " harness" + (p.usedBy.length > 1 ? "es" : "") : null].filter(Boolean).join(" · "),
      p.url.startsWith("http://") && [" ", badge("unencrypted", "failed", "unencrypted")]),
      p.disabled && p.usedBy.length > 0 && h("div", { class: "note warn small" },
        "Switched off, but " + p.usedBy.join(", ") + (p.usedBy.length > 1 ? " use" : " uses") + " it: they cannot reach their model until it is on again, or they pick another connection.")),
    h("button", { class: "icon-button", title: "Edit", "aria-label": "Edit " + p.name, onclick: () => editConnection(page, index) }, "⚙"),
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
    page.providers = res.providers;
    page.render();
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
  const url = h("input", { required: true, type: "url", autocomplete: "off" });
  const enabled = toggle(page.ui, !existing || !existing.disabled, () => {}, "Enabled");
  const verifyOut = h("div", { class: "small" });
  const auth = h("select", {}, Object.entries(AUTH).map(([k, a]) => h("option", { value: k }, a.label)));
  const { key, eye } = keyField(h, !!cred);
  const customHeader = h("input", { autocomplete: "off", placeholder: "X-My-Key", pattern: "[A-Za-z0-9\\-]{1,64}" });
  const name = h("input", { required: true, pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?", autocomplete: "off" });
  const local = h("input", { type: "checkbox" });
  const problem = h("div", {});
  const keyRow = h("div", { class: "row tight auth" }, auth, key, eye);
  // The Models section (editing an existing connection): what its rows
  // know, once fetched. A connection's hidden models stay in the list
  // when nothing was fetched (the connection round-trips them), so
  // re-opening and saving again keeps them.
  const hidden = new Set(existing && existing.hiddenModels || []);
  const models = existing ? modelsSection(page, existing) : null;
  const sync = () => {
    key.hidden = auth.value === "none";
    // The eye only appears once there is something to show: a stored
    // key never travels back to the browser, so while the box is empty
    // the button would do nothing.
    if (key.hidden || key.value === "") eye.hidden = true;
    customHeader.closest && (customHeader.parentElement && (customHeader.parentElement.hidden = auth.value !== "custom"));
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
      provider: { name: name.value.trim() || "test", type: type.value, url: url.value.trim().replace(/\/+$/, ""), local: local.checked },
      header: auth.value === "custom" ? customHeader.value.trim() : a.header,
      prefix: a.prefix,
    };
  };
  const verify = async () => {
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
    const c = current();
    const next = page.providers.map(plain);
    const p = { ...c.provider, credential: undefined, disabled: !enabled.checked || undefined };
    // The hide list: what the fetched rows say once a list was fetched;
    // otherwise the connection's list as it is (a model the server no
    // longer lists stays hidden until the list is fetched again).
    p.hiddenModels = models && models.state.fetched ? [...models.state.ids] : (hidden.size > 0 ? [...hidden] : undefined);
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
    h("button", { type: "button", class: "icon-button", "aria-label": "Close", onclick: () => dialog.close() }, "✕")),
  h("div", { class: "form-stack" },
    h("label", {}, "Connection type", type),
    h("label", {}, "URL", h("div", { class: "row tight" }, url,
      h("button", { type: "button", class: "icon-button", title: "Check the connection", "aria-label": "Check the connection", onclick: verify }, "⟳"), enabled)),
    verifyOut,
    h("label", {}, "Auth", keyRow),
    h("span", { class: "muted note" }, "The key is kept as a secret and sent only to this address; agents never see it."),
    models ? models.section : null,
    h("details", { open: !existing }, h("summary", {}, "Advanced"),
      h("div", { class: "form-stack" },
        h("label", {}, "Name", name, h("span", { class: "muted note" }, "How harnesses refer to this connection.")),
        h("label", { hidden: true }, "Header", customHeader),
        h("label", { class: "check" }, local, "It is in my own network (at home or at work)")))),
  problem,
  h("div", { class: "actions spread" },
    existing ? h("button", { type: "button", class: "danger", onclick: () => removeConnection(page, index) }, "Delete") : h("span", {}),
    h("button", { class: "primary" }, "Save")));
  set(dialog, form);
  sync();
  dialog.showModal();
}

// modelsSection is an existing connection's "Models" list: the models
// its server offers for chat, each with an "In pickers" toggle - on
// keeps the model in every picker (Home, harness form), off hides it.
// Under them, in a closed fold, the models the server itself dropped
// (it says they are images, embeddings, audio), each with the server's
// word beside it and no toggle - they are not offerable at all, so
// there is nothing to hide or show. The list is fetched when asked
// for, not when the dialog opens: a connection that does not answer
// should not make the dialog wait. Returns what the rows know:
// {fetched: whether a list arrived, ids: the hidden ones}.
function modelsSection(page, existing) {
  const { h, api, set } = page.ui;
  const state = { fetched: false, ids: new Set() };
  const rows = h("div", { class: "form-stack" });
  const status = h("span", { class: "muted note" });
  const load = h("button", { type: "button", onclick: () => ask() }, "Show models");
  const ask = async () => {
    load.disabled = true;
    status.textContent = "Asking " + existing.name + " for its models…";
    try {
      const r = await api("POST", "/api/providers/" + encodeURIComponent(existing.name) + "/models?view=manage");
      const list = r.models || [];
      state.fetched = true;
      state.ids = new Set(list.filter((m) => m.hidden).map((m) => m.id));
      const offered = list.filter((m) => !m.dropped);
      const notChat = list.filter((m) => m.dropped);
      set(rows,
        offered.length > 0
          ? h("div", { class: "models-head muted small" }, "In pickers")
          : null,
        ...offered.map((m) => modelRow(page, state, m)),
        notChat.length > 0
          ? h("details", {}, h("summary", {}, "Not chat models (" + notChat.length + ")"),
            h("div", { class: "form-stack" }, ...notChat.map((m) => droppedRow(page, m))))
          : null);
      status.textContent = offered.length + " model" + (offered.length === 1 ? "" : "s") + " it offers" +
        (notChat.length > 0 ? ", " + notChat.length + " it says are not chat models" : "") + ".";
    } catch (err) {
      status.textContent = "Could not list its models (" + err.message + ").";
    } finally {
      load.disabled = false;
    }
  };
  const section = h("div", { class: "models-section form-stack" },
    h("h3", {}, "Models"),
    h("span", { class: "muted note" }, "Off means the model is hidden from the pickers. Saving the connection stores your choice."),
    h("div", { class: "row tight" }, load, status),
    rows);
  return { section, state };
}

// modelRow is one offered model: its name and the "In pickers" toggle,
// on while it is not hidden.
function modelRow(page, state, m) {
  const { h } = page.ui;
  const name = h("span", { class: "mono" }, m.id);
  const check = h("input", { type: "checkbox", class: "switch", checked: !state.ids.has(m.id), "aria-label": "In pickers: " + m.id });
  check.addEventListener("change", () => {
    if (check.checked) state.ids.delete(m.id);
    else state.ids.add(m.id);
  });
  return h("label", { class: "check" }, check, name);
}

// droppedRow is one model the server says is not a chat model: greyed,
// with its word beside it (under the name when the width asks), and no
// toggle - hiding it changes nothing, and it cannot be brought back.
function droppedRow(page, m) {
  const { h } = page.ui;
  const name = h("span", { class: "mono" }, m.id);
  return h("div", { class: "model-dropped muted" }, name,
    m.reason ? h("span", { class: "muted small" }, "the server says: " + m.reason) : null);
}

async function removeConnection(page, index) {
  const { say, fail } = page.ui;
  const p = page.providers[index];
  if (!(await ask("Delete the connection " + p.name + "?" + (p.usedBy.length > 0 ? " The harnesses that use it (" + p.usedBy.join(", ") + ") keep working: they have their own copy of the model." : "")))) return;
  const err = await save(page, page.providers.filter((_, i) => i !== index).map(plain));
  if (err) {
    fail(err);
    return;
  }
  document.getElementById("dialog").close();
  say("Deleted " + p.name + ". Its key stays under Secrets & variables.");
}
