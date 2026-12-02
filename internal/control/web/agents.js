// The All agents page: every agent in the library, what each one is doing,
// and the two ways to narrow the list - a search box and a handful of chips
// that say what a person means ("needs you", "failed").
//
// One call fills it: the Control Center asks the runners, not the browser.

// AGENT_WORDS says an agent's state in the words you would use out loud.
// "cannot tell" is one of them on purpose: a runner that did not answer is
// not evidence that an agent is idle.
const AGENT_WORDS = {
  needs_you: "needs you",
  running: "running",
  failed: "failed",
  scheduled: "scheduled",
  idle: "idle",
  unknown: "cannot tell",
};

function agentDot(status) {
  if (status === "needs_you") return "y";
  if (status === "running") return "g";
  if (status === "failed") return "r";
  return "n";
}

// CHIPS are the states a person looks for, in the order they matter.
const CHIPS = ["All", "Needs you", "Running", "Scheduled", "Failed"];
const CHIP_STATUS = { "Needs you": "needs_you", Running: "running", Scheduled: "scheduled", Failed: "failed" };

export function agentsView(deps, opts) {
  const { h, api, fmtTime } = deps;
  const root = opts.root;
  let agents = [];
  let errors = {};
  let chip = "All";
  let query = "";
  let runner = "";

  const box = h("input", {
    type: "search", placeholder: "Search by name or what it does",
    "aria-label": "Search agents",
    oninput: () => { query = box.value; draw(); },
  });
  const chips = CHIPS.map((label) => h("button", {
    class: "chip", type: "button",
    onclick: () => {
      chip = label;
      for (const c of chips) c.className = "chip" + (c === btn ? " on" : "");
      draw();
    },
  }, label));
  const btn = chips[0];
  const sel = h("select", {
    "aria-label": "Show only one runner",
    onchange: () => { runner = sel.value; draw(); },
  });
  const tools = h("div", { class: "agents-tools" }, box,
    h("div", { class: "chip-row" }, ...chips), sel);
  const head = h("div", { class: "head" },
    h("h1", {}, "Agents"),
    h("p", { class: "muted" }, "Every agent you have, and what each one is doing right now."));
  const note = h("p", { class: "agents-note muted" });
  const body = h("tbody", {});
  const table = h("div", { class: "table-wrap" },
    h("table", {},
      h("thead", {}, h("tr", {},
        h("th", {}, "Agent"), h("th", {}, "Status"), h("th", {}, "Runner"),
        h("th", {}, "Next / last run"))),
      body));

  root.replaceChildren(head, tools, note, table);

  async function load() {
    const d = await api("GET", "/api/agents");
    agents = (d && d.agents) || [];
    errors = (d && d.errors) || {};
    const dead = Object.keys(errors);
    note.textContent = dead.length
      ? dead.join(", ") + (dead.length === 1 ? " does not answer" : " do not answer") +
        ", so its agents may be missing from this list."
      : "";
    note.hidden = dead.length === 0;
    fillRunners();
    draw();
  }

  // fillRunners keeps the menu in step with what the list holds, and keeps
  // the choice you already made when the same runner is still there.
  function fillRunners() {
    const seen = [...new Set(agents.map((a) => a.runner).filter(Boolean))].sort();
    const had = runner;
    sel.replaceChildren(h("option", { value: "" }, "all runners"),
      ...seen.map((r) => h("option", { value: r }, r)));
    if (seen.includes(had)) {
      sel.value = had;
    } else {
      runner = "";
      sel.value = "";
    }
  }

  function draw() {
    const q = query.trim().toLowerCase();
    let list = agents;
    if (q) list = list.filter((a) => (a.name + " " + (a.description || "")).toLowerCase().includes(q));
    if (CHIP_STATUS[chip]) list = list.filter((a) => a.status === CHIP_STATUS[chip]);
    if (runner) list = list.filter((a) => a.runner === runner);
    if (list.length === 0) {
      const why = agents.length === 0 ? "No agents yet. Create one on Home."
        : "No agent matches this search.";
      body.replaceChildren(h("tr", {}, h("td", { colspan: "4" }, h("p", { class: "muted" }, why))));
      return;
    }
    body.replaceChildren(...list.map(row));
  }

  function row(a) {
    const hint = a.approvals > 0 ? a.approvals + (a.approvals === 1 ? " approval" : " approvals")
      : a.waiting > 0 ? "waits for you" : "";
    const when = !a.nextRun ? (a.lastEvent || a.finished) : a.nextRun;
    return h("tr", {
      class: "agents-row",
      // The name is the link, so the row stays a row; clicking anywhere in
      // it follows the same link.
      onclick: (ev) => {
        if (typeof location !== "undefined" && !(ev && ev.target && ev.target.tagName === "A")) {
          location.hash = "#/agent/" + encodeURIComponent(a.name);
        }
      },
    },
    h("td", {}, h("span", { class: "dot " + agentDot(a.status) }), " ",
      h("a", { class: "agents-open", href: "#/agent/" + encodeURIComponent(a.name) },
        h("span", { class: "agents-name" }, a.name)),
      h("div", { class: "muted" }, a.error || a.description || "")),
    h("td", {}, AGENT_WORDS[a.status] || a.status, hint ? h("div", { class: "muted" }, hint) : null),
    h("td", {}, a.runner || "–"),
    h("td", {}, a.nextRun ? "next " + fmtTime(a.nextRun) : when ? fmtTime(when) : "–"));
  }

  return { root, load };
}
