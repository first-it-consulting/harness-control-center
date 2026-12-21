// harnesses.js is the Harnesses page: the catalogue of the agent programs
// the runners carry, and the one setting each of them keeps - the thinking
// budget every agent using it starts from. A harness is read-only apart
// from that budget: its version comes from the runner's sandbox image, so
// the page edits a single number and shows the rest. The planned harnesses
// are greyed rows that open nothing: they say what they are, and a harness
// joins the live rows once a runner carries it.
import { pageHeader, pageHead, pageMeta, tabs, pill, listTable, saveBar } from "./components.js";
import { fmtNumber, numEngine, plural } from "./format.js";

// MIN_THINKING and MAX_THINKING are the bounds the Control Center holds a
// budget to (spec.MinThinkingTokens .. spec.MaxThinkingTokens). 0 means no
// cap. They are repeated here so the page can refuse a value the server
// would refuse before it sends it, and say the bound in the person's words.
const MIN_THINKING = 1024;
const MAX_THINKING = 262144;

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
// than 2.1.310 without reading them as one decimal.
function versionNewest(versions) {
  let best = null;
  for (const v of versions || []) {
    if (!best || newerThan(v.version, best)) best = v.version;
  }
  return best;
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

// thinkingText is the Defaults column: the budget a harness gives every
// agent, or that it decides for itself when the budget is 0.
function thinkingText(harness) {
  return harness.thinkingTokens > 0
    ? "Thinking max " + numEngine(harness.thinkingTokens)
    : "Thinking: no cap";
}

// harnessesView is the list: one row per harness a runner carries, with the
// version its runners report, the thinking default and how many agents use
// it. Clicking a row opens that harness.
export async function harnessesView(ui) {
  const { h, api, show } = ui;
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
          const newest = versionNewest(vs);
          return h("div", { class: "harnesses-versions" },
            vs.map((v) => (v.version === newest
              ? h("span", {}, v.runner + " · " + v.version)
              : h("span", { class: "harnesses-behind" }, v.runner + " · " + v.version + " – update ready"))));
        },
      },
      { key: "defaults", label: "Defaults", render: (r) => h("span", {}, r.planned ? "–" : thinkingText(r)) },
      { key: "agents", label: "Agents", render: (r) => String(r.agents || 0) },
      {
        key: "state",
        label: "State",
        render: (r) => (r.planned ? pill(h, "planned", "mute")
          : r.agents > 0 ? pill(h, "in use", "ok") : pill(h, "not used", "mute")),
      },
    ],
    rows: [],
    onRow: (r) => { location.hash = "#/harnesses/" + encodeURIComponent(r.name); },
    empty: "No harnesses yet.",
  });

  show(h("section", { class: "harnesses-root" }, head, table.el,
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
    table.setRows(page.harnesses.concat(PLANNED.map((p) => ({
      planned: true, noNav: true, dim: true,
      name: p.name, displayName: p.displayName, by: p.by,
      versions: [], thinkingTokens: 0, agents: 0,
    }))));
  };
  await page.reload();
}

// harnessPage is one harness's page: the Settings tab (the thinking budget,
// and what changing it does and does not do) and the Versions tab (the
// version each runner carries, read-only until a later release). There is
// no get-by-name endpoint, so the page reads the catalogue and finds its
// harness; an address nothing answers gets the way back.
export async function harnessPage(ui, name, tab0) {
  const { h, api, set, show, say, crumb } = ui;
  const page = { ui, name, harness: null };
  const TABS = [
    { id: "settings", label: "Settings" },
    { id: "versions", label: "Versions" },
  ];
  // The tab a deep link named, when it names one of the page's tabs; an
  // unknown one falls back to Settings, as the router's parts are untrusted.
  let tab = TABS.some((t) => t.id === tab0) ? tab0 : "settings";
  const head = h("div", { class: "agent-top" });
  const meta = h("div", { class: "agent-meta" });
  const tabBar = h("div", {});
  // The head block wears one plain div, as the agent's and the runner's do:
  // the title, the meta and the tabs keep the rhythm their own margins draw.
  const headBlock = h("div", {}, head, meta, tabBar);
  const panels = {
    settings: h("div", { class: "stack" }),
    versions: h("div", { class: "stack" }),
  };
  const pick = (id, fromUser) => {
    tab = id;
    for (const k of Object.keys(panels)) panels[k].hidden = k !== id;
    set(tabBar, tabs(h, TABS, tab, (t) => pick(t, true)));
    // The tab wears the address, so a deep link and back and forward all
    // reach it. Only a click moves it: the first paint reads the address
    // instead of rewriting it, so mounting does not fight the hash.
    if (fromUser) {
      const want = "#/harnesses/" + encodeURIComponent(page.name) + "/" + id;
      if (location.hash !== want) location.hash = want;
    }
  };
  show(h("section", { class: "harnesses-root" }, headBlock, panels.settings, panels.versions));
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
    paintHead();
    paintSettings();
    paintVersions();
  };

  function paintHead() {
    const hs = page.harness;
    pageHead(h, head, hs.displayName || hs.name, [], []);
    const used = hs.agents > 0 ? "used by " + plural(hs.agents, "agent") : "not used yet";
    pageMeta(h, meta, [publisherOf(hs.name) || null, used]);
    // The crumb the address could not know wears the display name, as the
    // title does: the address carries the harness's name, not its words.
    if (crumb) crumb(hs.displayName || hs.name);
  }

  function paintSettings() {
    const hs = page.harness;
    let saved = hs.thinkingTokens || 0;
    const problem = h("div", {});
    const input = h("input", {
      type: "number", min: "0", max: String(MAX_THINKING), step: "1",
      value: String(saved),
      // The bound is checked as it is typed, not only on Save: a value the
      // server would refuse says so on the spot, in the person's words.
      oninput: () => {
        bar.setDirty(true);
        const r = readBudget();
        if (r.error) set(problem, h("div", { class: "error-box" }, r.error));
        else set(problem);
      },
    });
    const bar = saveBar(h, {
      saveLabel: "Save",
      cleanNote: "Changes apply to the next run of " + plural(hs.agents || 0, "agent")
        + ". Schedules pick it up when re-saved.",
      onSave: () => save(),
      onDiscard: () => { input.value = String(saved); bar.setDirty(false); set(problem); },
    });

    // readBudget answers { value } or { error }: a budget is a whole number
    // of tokens, 0 for no cap, or inside the bounds the server holds.
    function readBudget() {
      const raw = String(input.value).trim();
      if (raw === "") return { error: "Enter a thinking budget, or 0 for no cap." };
      const n = Number(raw);
      if (!Number.isInteger(n) || n < 0) {
        return { error: "The thinking budget is a whole number of tokens, or 0 for no cap." };
      }
      if (n !== 0 && (n < MIN_THINKING || n > MAX_THINKING)) {
        return {
          error: "The thinking budget is 0 (no cap) or between "
            + fmtNumber(MIN_THINKING) + " and " + fmtNumber(MAX_THINKING) + " tokens.",
        };
      }
      return { value: n };
    }

    async function save() {
      set(problem);
      const r = readBudget();
      if (r.error) {
        set(problem, h("div", { class: "error-box" }, r.error));
        return;
      }
      try {
        await api("PUT", "/api/harness-catalog/" + encodeURIComponent(page.name), { thinkingTokens: r.value });
      } catch (err) {
        const errs = (err.data && err.data.errors) || [err.message];
        set(problem, h("div", { class: "error-box" }, errs.join("; ")));
        return;
      }
      saved = r.value;
      page.harness.thinkingTokens = r.value;
      bar.setSaved();
      say("Saved " + (page.harness.displayName || page.name) + ".");
    }

    set(panels.settings,
      h("div", { class: "harnesses-cols" },
        h("div", { class: "stack" },
          h("div", { class: "card" },
            h("div", { class: "card-head" },
              h("h2", {}, "Thinking"),
              h("span", { class: "muted small" }, "how long the model may think")),
            h("div", { class: "form-stack" },
              h("label", {}, "Thinking budget (tokens)", input,
                h("span", { class: "note" },
                  "Hard cap per answer for models outside Anthropic's API; there Claude Code decides. 0 = no cap."))),
            problem)),
        h("aside", { class: "card" },
          h("h3", { class: "card-title" }, "What it may do"),
          h("ul", { class: "harnesses-list" },
            h("li", {}, "Runs unattended inside the sandbox; the sandbox and the agent's permissions set the limits."),
            h("li", {}, "Settings here change cost and duration, not rights."),
            h("li", {}, "Every agent may override a setting; the override shows in hcc explain.")))),
      bar.el);
  }

  function paintVersions() {
    const hs = page.harness;
    const table = listTable(h, {
      chrome: false,
      columns: [
        { key: "runner", label: "Runner", render: (v) => v.runner },
        { key: "image", label: "Image", render: (v) => v.image },
        { key: "version", label: "Version", render: (v) => v.version },
      ],
      rows: hs.versions || [],
      empty: "No runner reports this harness yet.",
    });
    set(panels.versions,
      table.el,
      h("div", { class: "info-box" },
        h("b", {}, "Updating a harness"),
        h("span", {}, "A harness's version comes from the runner's sandbox image. To move a runner to a newer "
          + (hs.displayName || hs.name) + ", redeploy that runner with an updated image; a one-click update arrives in a later release.")));
  }

  await page.load();
}