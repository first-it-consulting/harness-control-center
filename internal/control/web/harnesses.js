// harnesses.js is the Harnesses page: the catalogue of the agent programs
// the runners carry, and the one setting each of them keeps - the thinking
// budget every agent using it starts from. A harness is read-only apart
// from that budget: its version comes from the runner's sandbox image, so
// the page edits a single number and shows the rest. The planned harnesses
// are greyed rows that open nothing: they say what they are, and a harness
// joins the live rows once a runner carries it.
import { askChoice } from "./ask.js";
import { pageHeader, pageHead, pageMeta, tabs, pill, listTable, saveBar, rowMenu } from "./components.js";
import { BASES, baseOf, fmtNumber, fmtTime, numEngine, plural } from "./format.js";
import { EFFORT_LEVELS } from "./levels.js";
import { formCheck, parseNumber } from "./validate.js";

// PUBLISHER names who makes each harness, for the quiet line under its
// name. The catalogue does not carry it, and only the harnesses that run
// have a row, so this stays a one-line table.
const PUBLISHER = { "claude-code": "Anthropic" };

// PLANNED are the agent programs the catalogue design names but no image
// carries yet. They wear greyed rows that say so and open nothing: a person
// sees the shape of the catalogue without a row that leads nowhere.
const PLANNED = [
  { name: "codex", displayName: "Codex", by: "by OpenAI" },
  { name: "pi", displayName: "pi", by: "coding agent" },
  { name: "opencode", displayName: "OpenCode", by: "open source" },
];

// versionNewest is the highest version a runner reports for a harness:
// versions are dotted numbers, compared part by part, so 2.1.353 is newer
// than 2.1.310 without reading them as one decimal. An image with no
// recorded version is no candidate: it is the one being updated from.
function versionNewest(versions) {
  let best = null;
  for (const v of versions || []) {
    if (!v.version) continue;
    if (!best || newerThan(v.version, best)) best = v.version;
  }
  return best;
}

// newestOf is the version an update brings: the registry's newest once it
// answered, or the highest a runner carries when that is newer (or nothing
// else is known).
function newestOf(name, versions) {
  const seen = versionNewest(versions);
  const rel = regCache[name] && regCache[name].version;
  return rel && (!seen || newerThan(rel, seen)) ? rel : seen;
}

// behindOf counts the runners an update is on offer for: everything that is
// not the newest, an image of an unknown version included.
function behindOf(name, versions) {
  const newest = newestOf(name, versions);
  return (versions || []).filter((v) => !v.version || v.version !== newest).length;
}

const updatesText = (n) => n + (n === 1 ? " update" : " updates");

// versionLine says how a harness stands in one line however many runners
// there are: the newest version any of them carries and on how many. Which
// runner has what is the Versions tab's to say.
export function versionLine(versions) {
  // One line per runner: a runner with a second base is still one runner, and
  // the default image speaks for it.
  const all = versions || [];
  const vs = all.filter((v) => !baseOf(v.image) || !all.some((x) => x.runner === v.runner && !baseOf(x.image)));
  const newest = versionNewest(vs);
  const unknown = vs.filter((v) => !v.version).length;
  if (!newest) return { text: "version unknown on " + plural(vs.length, "runner"), unknown: 0 };
  const on = vs.filter((v) => v.version === newest).length;
  const where = vs.length === 1 ? "1 runner"
    : on === vs.length ? (on === 2 ? "both runners" : "all " + on + " runners") : on + " of " + vs.length + " runners";
  return { text: newest + " on " + where, unknown };
}

// versionText is the version a row wears: what the manifest reported, or
// "unknown" for an image built before versions were recorded.
function versionText(v) {
  return v.version || "unknown";
}

// fmtAt is when an update happened, in the short form the log wears:
// "21 Dec, 17:09". A value that is not a date falls back to its own text.
function fmtAt(s) {
  const d = new Date(s);
  if (isNaN(d.getTime())) return String(s).slice(0, 16).replace("T", " ");
  const mo = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"][d.getMonth()];
  return d.getDate() + " " + mo + ", " + fmtTime(s);
}

// regCache remembers what the registry said per harness, so the pills
// compare against the registry's newest and a re-paint does not fetch again.
const regCache = {};

// updatePoll is the one timer that re-reads the runners while an update is
// in flight; cleared on every paint, so paints never stack timers.
let updatePoll = null;

// whoOf is who moved the image, in the log's words: the owner the Control
// Center names reads as "you", a named operator as themselves, and a call
// that went straight to the runner as "runner API".
function whoOf(by) {
  if (by === "owner") return "you";
  return by || "runner API";
}

// elapsed is how long a build has run: seconds in the first minute, so the
// page visibly moves from the click, then minutes.
function elapsed(at) {
  const s = Math.max(0, Math.round((Date.now() - new Date(at).getTime()) / 1000));
  return s < 60 ? s + " s" : Math.round(s / 60) + " min";
}

// humanSize is a size in the words a person reads, as the runner's own
// update log writes it: one decimal and a unit, thousands apart.
function humanSize(n) {
  const bytes = Number(n) || 0;
  if (bytes < 1000) return bytes + " B";
  const units = ["kB", "MB", "GB", "TB"];
  let v = bytes;
  let i = -1;
  do { v /= 1000; i++; } while (v >= 1000 && i < units.length - 1);
  return v.toFixed(1) + " " + units[i];
}

function newerThan(a, b) {
  const pa = String(a).split(".").map(Number);
  const pb = String(b).split(".").map(Number);
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const x = pa[i] || 0;
    const y = pb[i] || 0;
    if (x !== y) return x > y;
  }
  return false;
}

const LEAD = "The agent program that runs inside the sandbox. Each harness keeps its own settings; an agent only picks one.";
const FOOTER = "Versions come from the runners: each runner reports which harnesses its sandbox images carry. A harness appears here as soon as one runner has it.";

// publisherOf is the "by Anthropic" line, or nothing for a harness the page
// knows no publisher of.
function publisherOf(name) {
  const p = PUBLISHER[name];
  return p ? "by " + p : "";
}

// thinkingText is the Defaults column: what a harness gives every agent -
// the effort level and the thinking budget, either of which it may leave to
// the runtime.
function thinkingText(harness) {
  const parts = [];
  if (harness.effort) parts.push("Effort " + harness.effort);
  if (BASES[harness.base]) parts.push(BASES[harness.base].name);
  parts.push(harness.thinkingTokens > 0
    ? "Thinking max " + numEngine(harness.thinkingTokens)
    : "Thinking: no cap");
  return parts.join(" · ");
}

// harnessesView is the list: one row per harness a runner carries, with the
// version its runners report, the thinking default and how many agents use
// it. Clicking a row opens that harness.
export async function harnessesView(ui) {
  const { h, api, show, deviceName } = ui;
  const page = { harnesses: [] };

  const head = pageHeader(h, "Harnesses", LEAD);

  const table = listTable(h, {
    chrome: false,
    columns: [
      {
        key: "name",
        label: "Harness",
        // The name is bold text, not a link: the row is the thing you open,
        // and a link inside it would be a second, smaller way in.
        render: (r) => h("div", { class: "harnesses-name" },
          h("b", {}, r.displayName || r.name),
          (r.by || publisherOf(r.name)) ? h("span", { class: "muted small" }, r.by || publisherOf(r.name)) : null),
      },
      {
        key: "version",
        label: "Version on runners",
        render: (r) => {
          if (r.planned) return h("span", { class: "muted" }, "not in any image yet");
          const vs = r.versions || [];
          if (!vs.length) return h("span", { class: "muted" }, "not reported yet");
          const line = versionLine(vs);
          const behind = behindOf(r.name, vs);
          return h("div", { class: "harnesses-versions" },
            h("span", {}, line.text),
            line.unknown ? h("span", { class: "muted" }, "· " + line.unknown + " unknown") : null,
            behind ? h("a", {
              class: "risk medium update-pill", href: "#/harnesses/" + encodeURIComponent(r.name) + "/versions",
              title: "See which runners are behind",
              // The row opens the harness; the chip opens its Versions tab.
              onclick: (e) => { if (e && e.stopPropagation) e.stopPropagation(); },
            }, updatesText(behind)) : null);
        },
      },
      { key: "defaults", label: "Defaults", render: (r) => h("span", {}, r.planned ? "–" : thinkingText(r)) },
      { key: "agents", label: "Agents", render: (r) => String((r.agents || []).length) },
      {
        key: "state",
        label: "State",
        render: (r) => (r.planned ? pill(h, "planned", "mute")
          : (r.agents || []).length > 0 ? pill(h, "in use", "ok") : pill(h, "not used", "mute")),
      },
    ],
    rows: [],
    onRow: (r) => { location.hash = "#/harnesses/" + encodeURIComponent(r.name); },
    empty: "No harnesses yet.",
  });

  show(h("section", { class: "harnesses-root" }, head,
    // A paired device reads the library and steers its runs; the box says
    // once that the changes happen on the computer.
    deviceName ? h("div", { class: "info-box" },
      h("span", {}, "Changes are made on the computer the Control Center runs on.")) : null,
    table.el,
    h("p", { class: "muted" }, FOOTER)));

  page.reload = async () => {
    let list;
    try {
      list = await api("GET", "/api/harness-catalog");
    } catch (err) {
      // The catalogue cannot be read: the card says so, with the file's path
      // and the parser's sentence riding in the message.
      show(h("section", { class: "harnesses-root" }, head,
        h("div", { class: "empty" }, err.message)));
      return;
    }
    page.harnesses = (list && list.harnesses) || [];
    const paint = () => table.setRows(page.harnesses.concat(PLANNED.map((p) => ({
      planned: true, noNav: true, dim: true,
      name: p.name, displayName: p.displayName, by: p.by,
      versions: [], thinkingTokens: 0, agents: 0,
    }))));
    paint();
    // The registry says whether all of them are behind; the list does not
    // wait for it, and says what the runners know when it does not answer.
    // A paired device may not ask it.
    await Promise.all(page.harnesses.filter((x) => !deviceName && !regCache[x.name]).map((x) =>
      api("GET", "/api/harness-registry/" + encodeURIComponent(x.name))
        .then((rel) => { if (rel && rel.version) { regCache[x.name] = rel; paint(); } })
        .catch(() => {})));
  };
  await page.reload();
}

// harnessPage is one harness's page: the Settings tab (the thinking budget
// and the output cap every agent starts from, and what changing them does
// and does not do), the Versions tab (the version each runner carries,
// read-only until a later release) and the Used by tab (the agents the
// harness governs). There is no get-by-name endpoint, so the page reads the
// catalogue and finds its harness; an address nothing answers gets the way
// back.
export async function harnessPage(ui, name, tab0) {
  const { h, api, set, show, say, crumb } = ui;
  const page = { ui, name, harness: null };
  // The Versions tab wears an amber count of the runners behind the newest
  // version and the Used by tab the number of agents, once loaded; before
  // the catalogue answers, both wear their plain words.
  const tabItems = () => {
    const hs = page.harness;
    const behind = hs ? behindOf(name, hs.versions) : 0;
    return [
      { id: "settings", label: "Settings" },
      { id: "versions", label: behind ? ["Versions", pill(h, updatesText(behind), "warn")] : "Versions" },
      { id: "usedby", label: hs ? "Used by (" + (hs.agents || []).length + ")" : "Used by" },
    ];
  };
  // The tab a deep link named, when it names one of the page's tabs; an
  // unknown one falls back to Settings, as the router's parts are untrusted.
  let tab = tabItems().some((t) => t.id === tab0) ? tab0 : "settings";
  const head = h("div", { class: "agent-top" });
  const meta = h("div", { class: "agent-meta" });
  const tabBar = h("div", {});
  // The head block wears one plain div, as the agent's and the runner's do:
  // the title, the meta and the tabs keep the rhythm their own margins draw.
  const headBlock = h("div", {}, head, meta, tabBar);
  const panels = {
    settings: h("div", { class: "stack" }),
    versions: h("div", { class: "stack" }),
    usedby: h("div", { class: "stack" }),
  };
  const pick = (id, fromUser) => {
    tab = id;
    for (const k of Object.keys(panels)) panels[k].hidden = k !== id;
    set(tabBar, tabs(h, tabItems(), tab, (t) => pick(t, true)));
    // The tab wears the address, so a deep link and back and forward all
    // reach it. Only a click moves it: the first paint reads the address
    // instead of rewriting it, so mounting does not fight the hash.
    if (fromUser) {
      const want = "#/harnesses/" + encodeURIComponent(page.name) + "/" + id;
      if (location.hash !== want) location.hash = want;
    }
  };
  show(h("section", { class: "harnesses-root" }, headBlock, panels.settings, panels.versions, panels.usedby));
  pick(tab, false);

  const missing = (why) => show(h("section", { class: "harnesses-root" },
    h("div", { class: "empty" }, h("h1", {}, name),
      h("p", { class: "muted" }, why),
      h("a", { class: "button primary", href: "#/harnesses" }, "All harnesses"))));

  page.load = async () => {
    let list;
    try {
      list = await api("GET", "/api/harness-catalog");
    } catch (err) {
      missing(err.message);
      return;
    }
    const harness = ((list && list.harnesses) || []).find((x) => x.name === name);
    if (!harness) {
      missing('The catalogue has no harness named "' + name + '".');
      return;
    }
    page.harness = harness;
    // The runners answer the kind column ("this Mac", "ssh <host>"); a
    // catalogue that answers without them still paints, kindless.
    page.runners = await api("GET", "/api/runners").catch(() => []);
    paintHead();
    paintSettings();
    paintVersions();
    paintUsedBy();
    // The tab labels wear what the catalogue answered (the update count,
    // the agent count), so the bar is repainted now that it can.
    pick(tab, false);
  };

  function paintHead() {
    const hs = page.harness;
    pageHead(h, head, hs.displayName || hs.name, [], []);
    const n = (hs.agents || []).length;
    const used = n > 0 ? "used by " + plural(n, "agent") : "not used yet";
    pageMeta(h, meta, [publisherOf(hs.name) || null, used]);
    // The crumb the address could not know wears the display name, as the
    // title does: the address carries the harness's name, not its words.
    if (crumb) crumb(hs.displayName || hs.name);
  }

  function paintSettings() {
    const hs = page.harness;
    let saved = hs.thinkingTokens || 0;
    let savedOut = hs.maxOutputTokens || 0;
    let savedEffort = hs.effort || "";
    let savedTurns = hs.maxTurns || 0;
    let savedBase = BASES[hs.base] ? hs.base : "";
    const problem = h("div", {});
    // numField is one number of the form: a text box, because a number box
    // keeps "" for a letter while it shows the letter; its own error line
    // under it, read as it is typed; and what it would save. empty is what a
    // blank field means: a number, or the sentence that asks for one.
    const fields = [];
    // Said, never enforced: so low a limit stops almost every task.
    const turnsHint = h("span", { class: "field-hint", hidden: !(savedTurns === 1 || savedTurns === 2) }, "Few tasks finish in so few turns.");
    const numField = (path, value, empty, attrs) => {
      const err = h("p", { class: "field-error", hidden: true });
      const f = {
        err,
        el: h("input", { type: "text", inputmode: "numeric", autocomplete: "off", ...attrs, oninput: () => { bar.setDirty(true); check(); } }),
        problem: () => (f.el.value.trim() === "" ? (typeof empty === "string" ? empty : null) : formCheck(path, f.el.value)),
        value: () => (f.el.value.trim() === "" ? empty : parseNumber(path, f.el.value)),
        show: (n) => { f.el.value = n || typeof empty === "string" ? fmtNumber(n) : ""; },
      };
      f.show(value);
      fields.push(f);
      return f;
    };
    const check = () => {
      let bad = 0;
      for (const f of fields) {
        const why = f.problem();
        f.err.textContent = why || "";
        f.err.hidden = !why;
        f.el.classList.toggle("invalid", Boolean(why));
        f.el.setAttribute("aria-invalid", why ? "true" : "false");
        if (why) bad++;
      }
      turnsHint.hidden = !(turnsF.value() === 1 || turnsF.value() === 2);
      bar.setBlocked(bad > 0);
      return bad === 0;
    };
    const budgetF = numField("spec.model.thinkingTokens", saved, "enter a number, or 0 for no cap");
    const turnsF = numField("spec.budget.maxTurns", savedTurns, "enter a number, or 0 for no limit");
    const outF = numField("spec.model.maxOutputTokens", savedOut, 0, { placeholder: fmtNumber(32000) });
    const effortSel = h("select", { onchange: () => bar.setDirty(true) },
      [["", "not set – " + (hs.displayName || hs.name) + " decides"], ...EFFORT_LEVELS.map((l) => [l, l])]
        .map(([v, l]) => h("option", { value: v, selected: v === (hs.effort || "") }, l)));
    // The base every agent of this harness runs on unless it names one. It is
    // there only where some runner has a second base, or one is chosen: then it
    // moves agents, and the line under it says which runners cannot take them.
    const baseSel = h("select", { onchange: () => { bar.setDirty(true); paintBase(); } },
      [["", "Alpine (the default)"], ...Object.keys(BASES).map((b) => [b, BASES[b].name])]
        .map(([v, l]) => h("option", { value: v, selected: v === savedBase }, l)));
    const baseNote = h("span", { class: "note" });
    const without = (b) => [...new Set((hs.versions || []).map((v) => v.runner))]
      .filter((r) => !(hs.versions || []).some((v) => v.runner === r && baseOf(v.image) === b));
    const paintBase = () => {
      const b = baseSel.value;
      const missing = b ? without(b) : [];
      baseNote.textContent = !b ? "The Linux inside the sandbox. An agent may choose its own."
        : BASES[b].why + (missing.length ? " Not on " + missing.join(", ") + ": agents that run there will not start until you add it on the Versions tab, or they choose Alpine." : "");
    };
    paintBase();
    const baseCard = savedBase || (hs.versions || []).some((v) => baseOf(v.image))
      ? h("div", { class: "card" },
        h("div", { class: "card-head" }, h("h2", {}, "Base"), h("span", { class: "muted small" }, "the Linux inside the sandbox")),
        h("div", { class: "form-stack" }, h("div", { class: "row" }, h("label", {}, "Base", baseSel, baseNote))))
      : null;
    const bar = saveBar(h, {
      saveLabel: "Save",
      cleanNote: "Changes apply to the next run of " + plural((hs.agents || []).length, "agent")
        + ". Schedules pick it up when re-saved.",
      onSave: () => save(),
      onDiscard: () => {
        budgetF.show(saved);
        outF.show(savedOut);
        turnsF.show(savedTurns);
        effortSel.value = savedEffort;
        baseSel.value = savedBase;
        paintBase();
        check();
        bar.setDirty(false);
        set(problem);
      },
    });

    async function save() {
      set(problem);
      if (!check()) return;
      // An empty choice is the runtime's own decision, stored as "".
      const next = {
        thinkingTokens: budgetF.value(), maxOutputTokens: outF.value(), maxTurns: turnsF.value(),
        effort: EFFORT_LEVELS.includes(effortSel.value) ? effortSel.value : "",
        base: BASES[baseSel.value] ? baseSel.value : "",
      };
      try {
        await api("PUT", "/api/harness-catalog/" + encodeURIComponent(page.name), next);
      } catch (err) {
        const errs = (err.data && err.data.errors) || [err.message];
        set(problem, h("div", { class: "error-box" }, errs.join("; ")));
        return;
      }
      saved = next.thinkingTokens;
      savedOut = next.maxOutputTokens;
      savedEffort = next.effort;
      savedTurns = next.maxTurns;
      savedBase = next.base;
      Object.assign(page.harness, next);
      // The fields show what was saved, grouped.
      budgetF.show(saved);
      outF.show(savedOut);
      turnsF.show(savedTurns);
      bar.setSaved();
      say("Saved " + (page.harness.displayName || page.name) + ".");
    }

    // The risk pill is the engine's word on a bare harness of this runtime:
    // the harness itself asks for nothing, so the rating says what an agent
    // adding its own permissions would inherit before it adds them.
    const riskPill = h("span", { class: "pill mute" }, "…");
    if (ui.deviceName) riskPill.hidden = true;
    else api("POST", "/api/check", {
      yaml: "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: probe, description: probe}\nspec:\n  runtime: "
        + page.name + "\n  prompt: hi\n",
    }).then((chk) => {
      set(riskPill, pill(h, String((chk && chk.risk) || "unknown"), "ok"));
    }).catch(() => set(riskPill, pill(h, "unknown", "mute")));

    set(panels.settings,
      h("div", { class: "harnesses-cols" },
        h("div", { class: "stack" },
          h("div", { class: "card" },
            h("div", { class: "card-head" },
              h("h2", {}, "Thinking and effort"),
              h("span", { class: "muted small" }, "how hard and how long the model works")),
            h("div", { class: "form-stack" },
              h("div", { class: "row" },
                h("label", {}, "Effort", effortSel,
                  h("span", { class: "note" },
                    "Set as CLAUDE_CODE_EFFORT_LEVEL for Claude Code; whether a local model uses it depends on the model.")),
                h("label", {}, "Thinking budget (tokens)", budgetF.el, budgetF.err,
                  h("span", { class: "note" },
                    "Hard cap per answer. 0 = no cap. (At Anthropic's API Claude Code decides.)"))))),
          h("div", { class: "card" },
            h("div", { class: "card-head" },
              h("h2", {}, "Run limits"),
              h("span", { class: "muted small" }, "defaults for every agent")),
            h("div", { class: "form-stack" },
              h("div", { class: "row" },
                h("label", {}, "Max turns", turnsF.el, turnsF.err, turnsHint,
                  h("span", { class: "note" },
                    "Each tool call takes a turn, and so does the final answer: a task with two tool calls needs at least 3. 0 means no limit.")),
                h("label", {}, "Output per answer (tokens)", outF.el, outF.err,
                  h("span", { class: "note" },
                    "Claude Code's default is " + fmtNumber(32000) + ". The most one answer may reach."))))),
          baseCard,
          // The refusal sits under the fields it came from, not below the
          // versions table: a person who typed a bad turn limit reads it
          // where they typed it.
          problem,
          versionsCard()),
        h("aside", { class: "card" },
          h("h2", {}, "What it may do"),
          ui.deviceName ? null : h("p", { class: "risk-line" }, "Risk: ", riskPill),
          h("ul", { class: "harnesses-list" },
            h("li", {}, "Runs unattended inside the sandbox; the sandbox and the agent's permissions set the limits."),
            h("li", {}, "Settings here change cost and duration, not rights."),
            h("li", {}, "Every agent may override a setting; the override shows in hcc explain.")))),
      ui.deviceName ? null : bar.el);
    if (ui.deviceName) for (const el of [effortSel, baseSel, ...fields.map((f) => f.el)]) el.disabled = true;
  }

  function paintVersions() {
    const hs = page.harness;
    const vs = hs.versions || [];
    const regRel = regCache[page.name] || null;
    const newest = newestOf(page.name, vs);
    const runners = page.runners || [];
    const kindOf = (name) => {
      const r = runners.find((x) => x.name === name);
      const t = (r && r.status && r.status.target) || "";
      if (t === "local") return "This Mac";
      if (t.startsWith("server:")) return "Linux";
      return t;
    };
    // The update the runner reports for one image, when it reports one.
    const updateOf = (v) => {
      const r = runners.find((x) => x.name === v.runner);
      const st = r && r.status;
      return (st && st.harnessUpdates && st.harnessUpdates[v.image]) || null;
    };

    // The registry box: what the npm registry says is newest, and the
    // update policy that will one day act on it. The policy wears its
    // disabled face until the one-click update arrives.
    const policy = h("select", {},
      ["Ask me", "Always newest, when idle", "Stay on this version"].map((o) => h("option", { selected: o === "Ask me" }, o)));
    // An update is on its way: it builds, or waits for the image's jobs.
    const inFlight = (u) => Boolean(u) && (u.state === "building" || u.state === "waiting");
    // busyReason says why a runner takes no update and no delete now. An
    // install of the runner itself uses the same door as an update over ssh.
    const busyReason = (v, forUpdate) => {
      const r = runners.find((x) => x.name === v.runner) || {};
      if (inFlight(updateOf(v))) return "an update is running on this runner";
      if (r.installing) return "the runner itself is being updated";
      if (!forUpdate && r.status && r.status.running > 0) return "a job is running";
      return "";
    };
    const startUpdate = (runner, action, image) => {
      api("POST", "/api/harness-catalog/" + encodeURIComponent(page.name) + "/update", { runner: runner, action: action || "update", ...(baseOf(image) ? { base: baseOf(image) } : {}) })
        .then(async () => {
          // The runners feed the panel: re-read them so the new state
          // (building, waiting) shows without a full page reload.
          page.runners = await api("GET", "/api/runners").catch(() => page.runners);
          paintVersions();
        })
        .catch((err) => say(String((err && err.message) || err)));
    };
    // The update chip, the runner list's own element and classes: yellow to
    // catch the image up to the newest release, red to retry one that
    // failed. The newest wears nothing beside its version, and a row with a
    // build in flight wears nothing either - the State column says what that
    // row is doing.
    const updateChip = (v) => {
      const u = updateOf(v) || {};
      if (ui.deviceName || busyReason(v, true)) return null;
      if (v.version && v.version === newest) return null;
      if (u.state === "failed") {
        const reason = u.detail || "the runner gave no reason";
        return h("button", {
          class: "risk update-pill pill-hit", type: "button",
          title: "Update failed: " + reason + ". Click to try again",
          onclick: () => startUpdate(v.runner, v.adding ? "add" : "update", v.image),
        }, " retry");
      }
      return h("button", {
        class: "risk medium update-pill pill-hit", type: "button",
        title: "Update to " + (newest || "the newest release"),
        onclick: () => startUpdate(v.runner, "update", v.image),
      }, " update");
    };

    const regBox = h("div", { class: "info-box" }, h("span", { class: "muted" }, "Asking the npm registry…"));
    const renderReg = (rel) => set(regBox,
      h("div", { class: "info-head" },
        h("div", { class: "reg-col" },
          h("b", {}, "Newest release: " + rel.version),
          h("span", {}, "Released " + String(rel.released).slice(0, 10) + " · checksum ",
            h("span", { title: rel.checksum }, String(rel.checksum).slice(0, 16) + "…"),
            " from the npm registry · ",
            h("a", { href: "https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md" }, "What's new"))),
        h("div", { class: "policy-row" }, h("label", {}, "Update policy"), policy,
          h("span", { class: "muted" }, "Checks start in a later release."))));
    const renderRegFail = (err) => set(regBox,
      h("div", { class: "info-head" },
        h("div", { class: "reg-col" },
          h("b", {}, "Newest release: not reachable"),
          h("span", {}, String((err && err.message) || err) + " The versions below are what the runners report.")),
        h("div", { class: "policy-row" }, h("label", {}, "Update policy"), policy,
          h("span", { class: "muted" }, "Checks start in a later release."))));
    if (ui.deviceName) {
      // Updates start on the computer; the listener refuses the registry too.
      set(regBox, h("span", {}, "Versions are updated on the computer the Control Center runs on."));
    } else if (regRel) {
      renderReg(regRel);
    } else {
      api("GET", "/api/harness-registry/" + encodeURIComponent(page.name))
        // The tab's count reads the registry's answer too.
        .then((rel) => { regCache[page.name] = rel; paintVersions(); pick(tab, false); })
        .catch(renderRegFail);
    }

    const showImageDetails = (v) => {
      const dialog = typeof document.getElementById === "function" ? document.getElementById("dialog") : null;
      if (!dialog || typeof dialog.showModal !== "function") return;
      set(dialog,
        h("div", { class: "form-stack" },
          h("h2", {}, v.image + " on " + v.runner),
          h("p", { class: "muted" }, "Version reported: " + (v.version || "not reported") + " · runs on " + (kindOf(v.runner) || v.runner)),
          h("p", { class: "muted" }, "The runner's page lists its images and the tools they carry."),
          h("div", { class: "actions" },
            h("a", { class: "button", href: "#/runner/" + encodeURIComponent(v.runner) }, "Open the runner"),
            h("button", { type: "button", onclick: () => dialog.close() }, "Close"))));
      dialog.showModal();
    };

    // The older versions under a runner row: asked of the runner when the
    // row is opened and kept per runner, so the two-second poll never
    // re-asks. A runner that keeps no images over its API answers an error
    // and the row wears that instead of a list.
    // The answers are kept per image: a runner with two bases keeps older
    // versions of both.
    const keyOf = (v) => v.runner + " " + v.image;
    const keptOf = (v) => (page.kept || {})[keyOf(v)];
    const keptOpen = (v) => Boolean((page.openKept || {})[keyOf(v)]);
    const fetchKept = (v) => {
      page.kept = page.kept || {};
      page.kept[keyOf(v)] = { loading: true };
      api("GET", "/api/runners/" + encodeURIComponent(v.runner) + "/images/" + encodeURIComponent(v.image) + "/kept")
        .then((list) => { page.kept[keyOf(v)] = { list: list || [] }; paintVersions(); })
        .catch((err) => { page.kept[keyOf(v)] = { err: String((err && err.message) || err) }; paintVersions(); });
    };
    const toggleKept = (v) => {
      page.openKept = page.openKept || {};
      page.openKept[keyOf(v)] = !keptOpen(v);
      if (page.openKept[keyOf(v)] && !keptOf(v)) fetchKept(v);
      paintVersions();
    };
    const olderKept = (v) => {
      const k = keptOf(v);
      return k && k.list ? k.list.filter((x) => !x.current) : [];
    };
    const deleteKept = (v, x) => {
      api("DELETE", "/api/runners/" + encodeURIComponent(v.runner) + "/images/" + encodeURIComponent(v.image) +
        "/kept/" + encodeURIComponent(x.version))
        .then(async () => {
          // The row's own answer comes first: the older version is gone,
          // so the toggle and the expanded line go at once. The runners
          // are re-read behind it, and the row wears what they say.
          page.openKept = page.openKept || {};
          page.openKept[keyOf(v)] = false;
          delete (page.kept || {})[keyOf(v)];
          const rows = (page.harness && page.harness.versions) || [];
          const row = rows.find((x) => x.runner === v.runner && x.image === v.image);
          if (row) row.prev = "";
          paintVersions();
          page.runners = await api("GET", "/api/runners").catch(() => page.runners);
          paintVersions();
        })
        .catch((err) => say(String((err && err.message) || err)));
    };
    // A delete asks plainly, and names the version and the space it frees:
    // the image in use stays, and the roll back to the deleted one is gone.
    const confirmDelete = (v, olds) => {
      const dialog = typeof document.getElementById === "function" ? document.getElementById("dialog") : null;
      if (!dialog || typeof dialog.showModal !== "function") return;
      const freed = olds.reduce((n, x) => n + (x.size || 0), 0);
      set(dialog,
        h("div", { class: "form-stack" },
          h("h2", {}, olds.length === 1 ? "Delete " + (olds[0].version || "the older image") + "?" : "Delete the older versions?"),
          h("p", {}, olds.map((x) => (x.version || "(no version)") + " (" + humanSize(x.size) + ")").join(", ") +
            " - the runner frees " + humanSize(freed) + ". The image in use stays. You can no longer roll back to " +
            (olds.length === 1 ? olds[0].version || "it" : "any of them") + "."),
          h("div", { class: "actions" },
            h("button", {
              type: "button", class: "button danger",
              onclick: () => { dialog.close(); olds.forEach((x) => deleteKept(v, x)); },
            }, "Delete and free " + humanSize(freed)),
            h("button", { type: "button", onclick: () => dialog.close() }, "Keep"))));
      dialog.showModal();
    };
    const deleteOldVersions = (v) => {
      const ask = () => {
        const olds = olderKept(v);
        if (olds.length) confirmDelete(v, olds);
      };
      if (keptOf(v)) ask();
      else {
        page.kept = page.kept || {};
        page.kept[keyOf(v)] = { loading: true };
        api("GET", "/api/runners/" + encodeURIComponent(v.runner) + "/images/" + encodeURIComponent(v.image) + "/kept")
          .then((list) => { page.kept[keyOf(v)] = { list: list || [] }; ask(); })
          .catch((err) => say(String((err && err.message) || err)));
      }
    };

    // The expanded row: one line per kept older image - its version, its
    // date and its size - with the roll back and the red delete beside it.
    const keptPanel = (v) => {
      const k = keptOf(v);
      if (!k || k.loading) return h("span", { class: "muted small" }, "Asking the runner what it keeps…");
      if (k.err) return h("span", { class: "muted small" }, k.err);
      const olds = (k.list || []).filter((x) => !x.current);
      if (!olds.length) return h("span", { class: "muted small" }, "No older image is kept.");
      return h("div", { class: "kept-stack" }, olds.map((x) => h("div", { class: "kept-line" },
        h("b", {}, x.version || "(no version)"),
        h("span", { class: "muted small" }, fmtAt(x.builtAt) + " · " + (x.size ? humanSize(x.size) : "size not reported")),
        h("button", {
          type: "button", class: "button small", disabled: Boolean(busyReason(v, true)), title: busyReason(v, true),
          onclick: () => startUpdate(v.runner, "rollback", v.image),
        }, "Roll back"),
        h("button", {
          type: "button", class: "button small danger-outline", disabled: Boolean(busyReason(v)), title: busyReason(v),
          onclick: () => confirmDelete(v, [x]),
        }, "Delete"))));
    };

    // addable are the images of this harness the runner says it could build
    // beside v; a base this page has no words for is not offered.
    const addable = (v) => {
      const st = (runners.find((x) => x.name === v.runner) || {}).status || {};
      return baseOf(v.image) ? [] : (st.addableImages || []).filter((i) => baseOf(i) && i === v.image + "-" + baseOf(i) && !inFlight((st.harnessUpdates || {})[i]));
    };
    const confirmAdd = async (v, image) => {
      const base = BASES[baseOf(image)];
      const yes = await askChoice("Add " + base.name + " on " + v.runner + "?",
        [{ label: "Add it", primary: true }, { label: "Cancel" }],
        base.why + " The runner builds a second image beside the one it has: about 1 GB and some minutes. Running agents go on, and no agent changes until you choose it in its settings.");
      if (yes === "Add it") startUpdate(v.runner, "add", image);
    };
    const removable = (v) => (((runners.find((x) => x.name === v.runner) || {}).status || {}).removableImages || []).includes(v.image) && Boolean(baseOf(v.image));
    // Removing asks with the names of the agents that run on it: they stay as
    // they are and cannot start on this runner any more.
    const confirmRemove = async (v) => {
      const base = BASES[baseOf(v.image)];
      const agents = (await api("GET", "/api/harnesses").catch(() => []))
        .filter((a) => a.image === v.image).map((a) => a.name);
      const yes = await askChoice("Remove " + base.name + " from " + v.runner + "?",
        [{ label: "Remove it", danger: true }, { label: "Cancel", primary: true }],
        "The runner deletes this image and its older version and frees their space. " +
        (agents.length ? (agents.length === 1 ? "The agent " + agents[0] + " runs" : "The agents " + agents.join(", ") + " run") + " on it and will not start on this runner until you add it again or choose the default base."
          : "No agent uses it."));
      if (yes !== "Remove it") return;
      try {
        const got = await api("DELETE", "/api/runners/" + encodeURIComponent(v.runner) + "/images/" + encodeURIComponent(v.image));
        const list = await api("GET", "/api/harness-catalog").catch(() => null);
        const now = ((list && list.harnesses) || []).find((x) => x.name === page.name);
        page.harness.versions = now ? now.versions : page.harness.versions.filter((x) => !(x.runner === v.runner && x.image === v.image));
        page.runners = await api("GET", "/api/runners").catch(() => page.runners);
        say(base.name + " is removed from " + v.runner + (got && got.freed ? "; " + humanSize(got.freed) + " are free again." : "."));
        pick(tab, false);
        paintVersions();
      } catch (err) {
        say(String((err && err.message) || err), true);
      }
    };
    // beingAdded are the images on their way: no runner reports them yet, and
    // a build nobody can see looks like a click that did nothing.
    const beingAdded = () => runners.flatMap((r) => {
      const ups = (r.status && r.status.harnessUpdates) || {};
      return Object.keys(ups)
        .filter((i) => baseOf(i) && i === page.name + "-" + baseOf(i) && (ups[i].state !== "ready" || (page.awaited || []).includes(r.name + " " + i)) && !vs.some((v) => v.runner === r.name && v.image === i))
        .map((i) => ({ runner: r.name, image: i, version: "", adding: true }));
    });

    const table = listTable(h, {
      chrome: false,
      columns: [
        {
          key: "runner",
          label: "Runner",
          render: (v) => h("div", {}, h("b", {}, v.runner),
            kindOf(v.runner) ? h("span", { class: "muted small" }, " " + kindOf(v.runner)) : null,
            baseOf(v.image) ? h("div", { class: "muted small", title: BASES[baseOf(v.image)].why }, BASES[baseOf(v.image)].name) : null,
            // The older versions live under the row behind this toggle: the
            // count is what the runner says it keeps beside the live one.
            v.prev && !ui.deviceName ? h("div", {}, h("button", {
              type: "button", class: "link-button small", "aria-expanded": keptOpen(v) ? "true" : "false",
              onclick: () => toggleKept(v),
            }, (keptOpen(v) ? "▾ " : "▸ ") + "1 older version")) : null),
        },
        {
          key: "version",
          label: "Installed",
          // The version, and the update beside it as the runner list wears
          // it. An image built before versions were recorded has no version
          // to show: the page says so, and the chip offers the update that
          // gives it one.
          render: (v) => h("div", {},
            v.adding ? "not there yet" : v.version || (v.manifest === false ? "unknown (built before versions were recorded)" : "(not reported)"),
            updateChip(v)),
        },
        {
          key: "state",
          label: "State",
          render: (v) => {
            // One short line: the pill, then the phase or the reason on a
            // muted line under it, then the bar. Never one long line.
            const u = updateOf(v);
            if (u && u.state === "building") {
              // A build wears its phase and how long it has run: a stalled
              // build says where it stalled instead of looking broken. The
              // first minute counts in seconds, so the page visibly moves.
              // A thin bar slides under it so a long build reads as moving.
              return h("div", { class: "update-build" },
                h("div", {}, pill(h, "building", "warn")),
                h("div", { class: "muted small" },
                  (u.phase ? u.phase + " · " : "") + elapsed(u.at)),
                h("div", { class: "update-bar", "aria-hidden": "true" }, h("span", {})));
            }
            if (u && u.state !== "ready") {
              // A failed update also wears how much the build had already
              // fetched: that is the number that decides a retry.
              return h("div", {}, pill(h, u.state, u.state === "failed" ? "bad" : "warn"),
                h("div", { class: "muted small" },
                  [u.detail, u.state === "failed" && u.cached ? u.cached.replace(/^cache: /, "") : ""]
                    .filter(Boolean).join(" · ")));
            }
            const r = runners.find((x) => x.name === v.runner);
            if (r && r.installing) {
              return h("div", {}, pill(h, "runner updating", "warn"),
                h("div", { class: "muted small" }, r.installing.step || ""));
            }
            // The State column is the image's health and nothing of the
            // update: the Update column says whether one is on offer.
            return pill(h, "ready", "ok");
          },
        },
        {
          key: "act",
          label: "",
          render: (v) => {
            if (ui.deviceName || v.adding) return null;
            const why = busyReason(v);
            return rowMenu(h, v.runner, [
              // A rebuild builds the version the image already carries: an
              // image change (the effort and max-turns init) needs the same
              // version again, and the runner keeps the current image as
              // .prev. It waits on a build and on running jobs like every
              // other update, and says so on its face while it waits.
              {
                label: v.version ? "Rebuild " + v.version : "Rebuild (no version reported)",
                disabled: Boolean(why) || !v.version,
                title: why || (v.version ? "" : "the runner reports no version to rebuild"),
                fn: () => startUpdate(v.runner, "rebuild", v.image),
              },
              { label: "Other version…", disabled: true },
              // Another base is a second image beside this one: it is built
              // like an update and touches nothing that is there.
              ...addable(v).map((image) => ({
                label: "Add " + BASES[baseOf(image)].name + "…",
                disabled: Boolean(busyReason(v, true)), title: busyReason(v, true) || BASES[baseOf(image)].why,
                fn: () => confirmAdd(v, image),
              })),
              { label: "Show image details", fn: () => showImageDetails(v) },
              // Deleting frees an old image and never touches the one in
              // use: it waits for a job and a build to end, and says so on
              // its face while it waits.
              {
                label: v.prev ? "Delete old versions…" : "Delete old versions… (none kept)",
                danger: true,
                disabled: Boolean(why) || !v.prev,
                title: why || (v.prev ? "" : "no older version is kept"),
                fn: () => deleteOldVersions(v),
              },
              removable(v) && {
                label: "Remove " + BASES[baseOf(v.image)].name + "…", danger: true,
                disabled: Boolean(why), title: why || "Deletes this image; the default one stays.",
                fn: () => confirmRemove(v),
              },
            ].filter(Boolean), { bordered: true });
          },
        },
      ],
      // A new image stands under the runner it is built on.
      rows: beingAdded().reduce((rows, a) => {
        const at = rows.findLastIndex((v) => v.runner === a.runner);
        return at < 0 ? [...rows, a] : [...rows.slice(0, at + 1), a, ...rows.slice(at + 1)];
      }, vs.slice()),
      // A roll back uses the kept image up: with nothing kept there is no
      // toggle, and no panel left open under it.
      subrow: (v) => (keptOpen(v) && v.prev ? keptPanel(v) : null),
      empty: "No runner reports this harness yet.",
    });
    // The update log: what the runners remember of the updates they ran,
    // newest first: who moved the image, when, from which to which, and
    // the result. A runner that remembers nothing adds no line.
    const images = new Set(vs.map((v) => v.image));
    const events = [];
    for (const r of runners) {
      const st = r && r.status;
      for (const e of (st && st.harnessUpdateEvents) || []) {
        if (images.has(e.image)) events.push({ ...e, runner: r.name });
      }
    }
    events.sort((a, b) => String(b.at).localeCompare(String(a.at)));
    const logCard = events.length
      ? h("div", { class: "card" },
        h("h2", {}, "Update log"),
        events.map((e) => h("p", { class: "muted small" },
          fmtAt(e.at) + " · " + (runners.length > 1 ? e.runner + " · " : "") + whoOf(e.by) + " · " +
          // A delete is not a move: the line names the version it freed
          // and the space, as the runner wrote it.
          (e.state === "deleted"
            ? "deleted " + (baseOf(e.image) ? e.image + " " : "") + e.to + ", " + e.reason
            : e.image + " " + (e.from ? e.from + " → " + e.to : "added at " + e.to) + " · " + e.state +
              (e.rollback ? " (rollback)" : "") + (e.reason ? " · " + e.reason : "")))))
      : null;

    set(panels.versions,
      regBox,
      table.el,
      logCard,
      h("div", { class: "info-box" },
        h("b", {}, "What an update does"),
        h("span", {}, "The runner fetches the new version, checks its checksum and builds a fresh sandbox image next to the old one."),
        h("span", {}, "Running jobs finish on the old version; the next run starts on the new one. The old image stays for one rollback."),
        h("span", {}, "Deleting the older image frees its space; after that there is no roll back to it."),
        h("span", {}, "Each run records the harness version it used, so you see it on the run page.")));
    // A build wears its state until the runner reports otherwise. The page
    // re-reads the runners while any update is in flight, so a build that
    // fails leaves "building" without a reload.
    clearTimeout(updatePoll);
    // An image being added is in flight too, though no runner reports it yet.
    const waited = vs.concat(beingAdded());
    if ((page.awaited || []).length || waited.some((v) => inFlight(updateOf(v)))) {
      updatePoll = setTimeout(async () => {
        // The poll must not outlive the view that armed it: once the page
        // is off the document, nothing reads what it re-reads.
        if (panels.versions && panels.versions.isConnected === false) {
          clearTimeout(updatePoll);
          updatePoll = null;
          return;
        }
        // A runner that does not answer this once has not ended its build:
        // what it said last stands until it speaks again.
        const said = page.runners || [];
        const heardNow = await api("GET", "/api/runners").catch(() => null);
        // Silent is a runner that is there and says nothing, or all of them
        // when the list itself did not come. One that was removed is gone.
        const silent = (name) => !heardNow || heardNow.some((r) => r.name === name && !r.status);
        page.runners = (heardNow || said)
          .map((r) => (r.status ? r : { ...r, status: (said.find((x) => x.name === r.name) || {}).status }));
        const updateNow = (v) => (((page.runners.find((x) => x.name === v.runner) || {}).status || {}).harnessUpdates || {})[v.image];
        if (!waited.some((v) => inFlight(updateNow(v)))) {
          // The last update ended: what the runners carry is the catalogue's
          // to say, and what they keep beside it changed too. An image that
          // is ready but not in the catalogue yet is asked for again, a few
          // times: the catalogue asks the runners itself and may miss one.
          const list = await api("GET", "/api/harness-catalog").catch(() => null);
          const now = ((list && list.harnesses) || []).find((x) => x.name === page.name);
          const have = now ? now.versions || [] : hs.versions || [];
          const missing = waited.filter((v) => (!v.adding || (updateNow(v) || {}).state === "ready") &&
            !have.some((x) => x.runner === v.runner && x.image === v.image));
          // The rows of a silent runner stay until it is back, and a catalogue
          // that did not come says nothing about any of them.
          const denied = list ? missing.filter((v) => !silent(v.runner)) : [];
          page.asked = denied.length ? (page.asked || 0) + 1 : 0;
          if (page.asked >= 10) {
            page.asked = 0;
            for (const v of denied) missing.splice(missing.indexOf(v), 1);
          }
          page.awaited = missing.map((v) => v.runner + " " + v.image);
          hs.versions = have.concat(missing.filter((v) => !v.adding));
          page.kept = {};
          for (const v of hs.versions || []) if (keptOpen(v) && v.prev) fetchKept(v);
          pick(tab, false);
        }
        paintVersions();
      }, 2000);
      // A test harness keeps the process alive while a timer is pending;
      // the poll must not do that (browsers have no unref).
      if (updatePoll && typeof updatePoll.unref === "function") updatePoll.unref();
    }
  }

  function paintUsedBy() {
    const hs = page.harness;
    const rows = hs.agents || [];
    const table = listTable(h, {
      chrome: false,
      columns: [
        { key: "name", label: "Agent", render: (a) => h("b", {}, a.name) },
        { key: "target", label: "Runs on", render: (a) => a.target || "–" },
        {
          key: "own",
          label: "Own settings",
          render: (a) => (a.thinkingTokens > 0 ? "thinking " + numEngine(a.thinkingTokens) : "uses harness"),
        },
      ],
      rows,
      onRow: (a) => { location.hash = "#/agent/" + encodeURIComponent(a.name); },
      empty: "No agent uses this harness yet.",
    });
    set(panels.usedby, table.el);
  }

  // versionsCard is the Settings tab's third card: the runners and the
  // version each carries, the newest in green and the runners behind it a
  // link into the Versions tab.
  function versionsCard() {
    const hs = page.harness;
    const vs = hs.versions || [];
    const newest = versionNewest(vs);
    const table = listTable(h, {
      chrome: false,
      bare: true,
      columns: [
        { key: "runner", label: "Runner", render: (v) => v.runner },
        { key: "image", label: "Image", render: (v) => v.image },
        { key: "version", label: "Version", render: (v) => versionText(v) },
        {
          key: "state",
          label: "State",
          // Updating writes to the runner, so a paired device wears the
          // words and not the way to do it.
          render: (v) => (v.version === newest ? h("span", { class: "ok-text" }, "newest")
            : ui.deviceName ? h("span", { class: "muted" }, "behind")
              : h("a", { class: "link-button", href: "#/harnesses/" + encodeURIComponent(page.name) + "/versions" }, "Update…")),
        },
      ],
      rows: vs,
      empty: "No runner reports this harness yet.",
    });
    return h("div", { class: "card" },
      h("div", { class: "card-head" },
        h("h2", {}, "Versions on runners"),
        h("span", { class: "muted small" }, "reported by each runner")),
      table.el);
  }

  await page.load();
}
