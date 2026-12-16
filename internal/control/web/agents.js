// The All agents page: every agent in the library, what each one is doing,
// and the two ways to narrow the list - a search box and a handful of chips
// that say what a person means ("needs you", "failed").
//
// One call fills it: the Control Center asks the runners, not the browser.

import { tip } from "./shell.js";
import { why } from "./states.js";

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

// agentDot is the colour of that state. A run that ended well earns a green
// dot; an agent that never ran, or a runner that did not answer, stays grey
// (hcc-gb8a). Running and waiting keep their colours.
function agentDot(a) {
  if (a.status === "needs_you") return "y";
  if (a.status === "running") return "g";
  if (a.status === "failed") return "r";
  if (a.status === "idle" && a.jobState === "succeeded") return "g";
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
  let lastKey = "";

  const box = h("input", {
    type: "search", placeholder: "Search by name or what it does",
    "aria-label": "Search agents",
    oninput: () => { query = box.value; draw(); },
  });
  const chips = CHIPS.map((label) => h("button", {
    class: "chip" + (label === "All" ? " on" : ""), type: "button",
    onclick: () => {
      chip = label;
      mark();
      draw();
    },
    "data-label": label,
  }, label));

  // mark lights the chip that is chosen and says how many each one holds,
  // so a filter never hides its own size.
  function mark() {
    for (const c of chips) {
      const label = c.getAttribute("data-label");
      c.className = "chip" + (label === chip ? " on" : "");
    }
  }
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
  const table = h("div", { class: "table-wrap agents-table" },
    h("table", {},
      h("thead", {}, h("tr", {},
        h("th", {}, "Agent"), h("th", {}, "Risk"), h("th", {}, "Status"), h("th", {}, "Runner"),
        h("th", {}, "Next / last run"))),
      body));
  // On a phone the same list is a stack of cards: one row per agent, no
  // sideways table. Both are in the page; the CSS shows one.
  const cards = h("div", { class: "agents-cards" });

  root.replaceChildren(head, tools, note, table, cards);

  async function load() {
    const d = await api("GET", "/api/agents");
    set((d && d.agents) || [], (d && d.errors) || {});
  }

  // set takes a payload - from the load above or from the sidebar's shared
  // poll - and shows it.
  function set(list, errs) {
    agents = list;
    errors = errs;
    const dead = Object.keys(errors);
    note.textContent = dead.length
      ? dead.join(", ") + (dead.length === 1 ? " does not answer" : " do not answer") +
        ", so the agents meant for it cannot be checked right now."
      : "";
    note.hidden = dead.length === 0;
    fillRunners();
    counts();
    draw();
  }

  // counts puts the number of agents behind each chip on the chip.
  function counts() {
    for (const c of chips) {
      const label = c.getAttribute("data-label");
      const n = label === "All" ? agents.length
        : agents.filter((a) => a.status === CHIP_STATUS[label]).length;
      c.textContent = label + " " + n;
    }
  }

  // fillRunners keeps the menu in step with what the list holds. An open
  // dropdown is not rebuilt, or it closes under the hand reaching for it.
  let runnerNames = "";
  function fillRunners() {
    const seen = [...new Set(agents.map((a) => a.runner).filter(Boolean))].sort();
    if (seen.join(",") === runnerNames && (runner === "" || seen.includes(runner))) return;
    runnerNames = seen.join(",");
    sel.replaceChildren(h("option", { value: "" }, "all runners"),
      ...seen.map((r) => h("option", { value: r }, r)));
    if (seen.includes(runner)) {
      sel.value = runner;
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
    // The rows are only rebuilt when something changed: a poll must not
    // throw away the focus or the hover of someone reading the list.
    const key = list.map((a) => a.name + a.status + (a.jobState || "") + (a.nextRun || "") + (a.finished || "")).join("|");
    if (list.length === 0) {
      // Home does not exist yet (PR 4); point at what does.
      const why = agents.length === 0 ? "No agents yet. Start one with New agent."
        : "No agent matches this search.";
      body.replaceChildren(h("tr", {}, h("td", { colspan: "5" }, h("p", { class: "muted" }, why))));
      cards.replaceChildren(h("p", { class: "muted" }, why));
      lastKey = "";
      return;
    }
    if (key !== lastKey) {
      body.replaceChildren(...list.map(row));
      cards.replaceChildren(...list.map(cardRow));
      lastKey = key;
    }
  }

  function cardRow(a) {
    const hint = a.approvals > 0 ? a.approvals + (a.approvals === 1 ? " approval" : " approvals")
      : a.waiting > 0 ? "waits for you" : "";
    const when = !a.nextRun ? (a.lastEvent || a.finished) : a.nextRun;
    const href = "#/agent/" + encodeURIComponent(a.name);
    return h("a", { class: "card agents-card", href },
      h("div", { class: "agents-card-top" },
        h("b", {}, a.name),
        a.risk ? tip(h("span", { class: "badge " + a.risk }, a.risk), why(a.risk)) : null,
        h("span", { class: "agents-state" },
          h("span", { class: "dot " + agentDot(a), "aria-hidden": "true" }),
          tip(h("span", { class: "badge b-" + a.status }, AGENT_WORDS[a.status] || a.status), why(a.status)))),
      h("p", { class: "muted" }, a.error || a.description || ""),
      h("p", { class: "muted" }, [a.runner ? a.runner + (a.runnerOffline ? " (offline)" : "") : "",
        a.nextRun ? "next " + fmtTime(a.nextRun) : when ? "last " + fmtTime(when) : "", hint].filter(Boolean).join(" - ")));
  }

  function row(a) {
    const hint = a.approvals > 0 ? a.approvals + (a.approvals === 1 ? " approval" : " approvals")
      : a.waiting > 0 ? "waits for you" : "";
    const when = !a.nextRun ? (a.lastEvent || a.finished) : a.nextRun;
    const href = "#/agent/" + encodeURIComponent(a.name);
    return h("tr", {
      class: "agents-row",
      // The row is the thing you open; the name inside it is the real link,
      // so the keyboard and the middle click still work.
      onclick: (ev) => {
        if (ev && ev.target && ev.target.tagName === "A") return;
        // Someone selecting text in a row is not asking to leave it.
        const selNow = typeof getSelection === "function" ? getSelection() : null;
        if (selNow && !selNow.isCollapsed) return;
        location.hash = href;
      },
    },
    h("td", {},
      h("a", { class: "agents-open", href }, h("span", { class: "agents-name" }, a.name)),
      h("div", { class: "muted" }, a.error || a.description || "")),
    h("td", {}, a.risk ? tip(h("span", { class: "badge " + a.risk }, a.risk), why(a.risk)) : h("span", { class: "muted" }, "-")),
    h("td", {},
      // The dot repeats the word next to it, so it stays out of the way of
      // anyone reading aloud; the word is the one that carries the sentence.
      h("span", { class: "agents-state" },
        h("span", { class: "dot " + agentDot(a), "aria-hidden": "true" }),
        tip(h("span", { class: "badge b-" + a.status }, AGENT_WORDS[a.status] || a.status), why(a.status))),
      hint ? h("div", { class: "muted" }, hint) : null),
    // A runner that did not answer is named where its agent belongs, rather
    // than a dash: "gone, offline" is something a person can act on.
    h("td", {}, a.runner
      ? a.runner + (a.runnerOffline ? " " : "")
      : "–",
    a.runnerOffline ? h("span", { class: "muted" }, a.runner ? "offline" : "offline") : null),
    h("td", {}, a.nextRun ? "next " + fmtTime(a.nextRun) : when ? fmtTime(when) : "–"));
  }

  return { root, load, set };
}
