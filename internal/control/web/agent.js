// One page per agent: what this run is, whether it waits for you, what it
// may touch, what it spent, and what else it has run.
//
// The frame is the same whether the run is a live session or a job that came
// and went: only the middle changes - the conversation, or the console and
// what it handed back. Approvals that belong to this run are decided here,
// not in a banner somewhere else, because the question is about this run.

import { TERMINAL, plainState } from "./states.js";

const MAX_RUNS = 10;

// agentHash is the link to one run of one agent. Names are encoded because a
// harness is called whatever its author called it.
export function agentHash(job) {
  return "#/agent/" + encodeURIComponent(job.harness) + "/" +
    encodeURIComponent(job.runner) + "/" + encodeURIComponent(job.id);
}

// agentAnswer picks the agent's own words out of the console. The guest
// prints HCC-RESULT-BEGIN before the agent runs and HCC-RESULT-END after it,
// so everything outside them is the virtual machine starting and stopping.
// Our own marker lines are dropped from what is shown; the technical log
// keeps every line, so nothing is lost - and an agent that prints a marker of
// ours can only shorten what this block shows, never what the log holds.
function agentAnswer(text) {
  const lines = String(text || "").split("\n");
  const begin = lines.findIndex((l) => l.includes("HCC-RESULT-BEGIN"));
  if (begin < 0) return "";
  const rest = lines.slice(begin + 1);
  const end = rest.findIndex((l) => l.includes("HCC-RESULT-END") || l.includes("HCC-RESULT-ERROR"));
  return (end < 0 ? rest : rest.slice(0, end))
    .filter((l) => !isMarkerLine(l))
    .join("\n").trim();
}

// isMarkerLine says whether a console line is one of ours. The console shows
// control characters visibly, so a marker can arrive as
// "^[[?25hHCC-RESULTS saved": strip those first, then look at what is left.
function isMarkerLine(line) {
  const bare = line.replace(/\^\[+\[?[^a-zA-Z]*[a-zA-Z]?/g, "").trimStart();
  return /^HCC-[A-Z][A-Z-]*(\s|$)/.test(bare);
}

// agentView builds the page in opts.root and hands back load(), which app.js
// calls again on its own beat.
export function agentView(deps, opts) {
  const { h, api, fail, badge, say, fmtTime, fmtDuration, fmtBytes, plural, sessionView } = deps;
  const { harness, root } = opts;
  let { runner, id } = opts;

  const top = h("div", { class: "agent-top" });
  const asks = h("div", { class: "agent-asks" });
  const middle = h("div", { class: "agent-main" });
  const panel = h("div", { class: "agent-panel" });
  root.replaceChildren(top,
    h("div", { class: "agent-split" }, h("div", { class: "agent-col" }, asks, middle), panel));

  const consoleText = h("pre", { class: "console" }, "Loading...");
  let sessionMounted = null;   // the conversation is mounted once and keeps itself current
  let known = null;            // the last job we managed to read
  let scheds = [];             // this harness's schedules, fetched with the rest

  async function load() {
    const check = await get(() => api("GET", "/api/harnesses/" + encodeURIComponent(harness)), null);
    const jobs = (await get(() => api("GET", "/api/jobs"), { jobs: [] })).jobs || [];
    const mine = jobs.filter((j) => j.harness === harness);
    if (!runner || !id) {
      const newest = mine[0];   // /api/jobs is newest first
      if (newest) { runner = newest.runner; id = newest.id; }
    }
    scheds = ((await get(() => api("GET", "/api/schedules"), { schedules: [] })).schedules || [])
      .filter((sc) => sc.harness === harness);
    const job = (runner && id)
      ? await get(() => api("GET", "/api/runners/" + encodeURIComponent(runner) + "/jobs/" + encodeURIComponent(id)), null)
      : null;
    if (job) known = job;
    const shown = job || known;
    draw(check && check.check ? check.check : null, shown, mine);
    if (!(shown && shown.session)) await loadConsole(shown);
    drawMiddle(shown);
    await loadAsks(shown);
  }

  // get runs one call and answers fallback instead of throwing: this page is
  // built from four sources and one dead runner must not blank the others.
  async function get(fn, fallback) {
    try {
      return await fn();
    } catch {
      return fallback;
    }
  }

  function draw(c, j, mine) {
    const state = j ? j.state : "unknown";
    const done = j ? TERMINAL.has(state) : false;
    top.replaceChildren(
      h("div", {}, h("h1", {}, harness),
        h("p", { class: "muted" }, j
          ? plainState(state) + " - run " + j.id + (j.runner ? " on " + j.runner : "") +
            (j.started ? ", started " + fmtTime(j.started) : "")
          : "Nothing has run yet, or no runner answered.")),
      h("div", { class: "actions" },
        h("button", { class: "primary", type: "button", onclick: () => runNow(c) }, "Run now"),
        h("a", { class: "button", href: "#/harness/" + encodeURIComponent(harness) }, "Edit"),
        !done && j && h("button", { class: "danger", type: "button", onclick: () => stop(j) }, "Stop")));

    drawPanel(c, j, mine, scheds);
    if (!j) {
      middle.append(h("p", { class: "muted" },
        "No runner reachable, so there is nothing to show about this agent yet."));
    }
  }

  function drawMiddle(j) {
    if (j && j.session) {
      const path = jobPath(j);
      if (sessionMounted !== path) {
        sessionMounted = path;
        middle.replaceChildren(sessionView({ h, api, fail, badge, fmtTime }, path, j));
      }
      return;
    }
    sessionMounted = null;
    const kids = [];
    if (j && j.error) kids.push(h("div", { class: "agent-error error-box" }, "Why it ended: ", j.error));
    const answer = j && TERMINAL.has(j.state) ? agentAnswer(consoleText.textContent) : null;
    if (answer !== null) {
      // What the agent said, then what it made, then the machine noise - in
      // that order, because that is the order a person wants it in.
      kids.push(h("h2", {}, "Answer"),
        answer === "" ? h("p", { class: "muted" }, "The agent printed nothing.")
          : h("pre", { class: "agent-answer" }, answer),
        ...results(j),
        h("details", { class: "agent-log" },
          h("summary", {}, "Technical log (sandbox console)"),
          h("p", { class: "muted" }, "Everything the sandbox printed while it ran, including the virtual machine starting. Control characters are shown visibly."),
          consoleText));
    } else {
      kids.push(...(j ? results(j) : []));
      kids.push(h("h2", {}, "Console"),
        h("p", { class: "muted" }, "What the sandbox printed while it ran. Control characters are shown visibly."),
        consoleText);
    }
    middle.replaceChildren(...kids);
  }

  function results(j) {
    const r = j.results;
    if (!r) {
      return TERMINAL.has(j.state)
        ? [h("h2", {}, "Results"), h("p", { class: "muted" }, "This run handed nothing back.")]
        : [];
    }
    const out = [h("h2", {}, "Results")];
    if (r.files > 0) {
      out.push(h("p", {}, plural(r.files, "file") + ", " + fmtBytes(r.bytes) + ". ",
        h("button", { type: "button", onclick: () => download(j) }, "Download (.tar)")),
      h("p", { class: "muted" }, "Written by the agent: review it like any download before running anything in it."));
    } else {
      out.push(h("p", { class: "muted" }, "No files."));
    }
    if (r.error) out.push(h("div", { class: "error-box" }, "Problem: " + r.error));
    if (r.skipped && r.skipped.length) {
      out.push(h("p", { class: "muted" }, "Left out (only plain files and folders with safe names are kept):"),
        h("ul", {}, r.skipped.map((sk) => h("li", {}, h("code", {}, sk)))));
    }
    return out;
  }

  function drawPanel(c, j, mine, scheds) {
    const reach = (c && c.reach) || { hosts: [] };
    const hosts = reach.hosts || [];
    const budget = [];
    if (c && c.maxCostUSD) budget.push("$" + c.maxCostUSD.toFixed(2));
    if (c && c.maxTokens) budget.push(plural(c.maxTokens, "token"));
    panel.replaceChildren(
      section("Environment",
        row("Runner", (j && j.runner) || (c && c.target) || "unknown"),
        row("Model", (j && j.model) || "the runtime's default"),
        c && c.risk ? row("Risk", c.risk) : null),
      section("May reach",
        hosts.length === 0 ? h("p", { class: "muted" }, "It has no network.")
          : h("ul", { class: "agent-hosts" }, hosts.map((host) => h("li", {
            class: "agent-host",
            // The port is nearly always 443, so it goes on the hover rather
            // than in the middle of every line.
            title: host.ports && host.ports.length ? "on port " + host.ports.join(", ") : "the usual port",
          }, host.host))),
        reach.private ? h("p", { class: "muted" }, "It may also reach machines on your own network.") : null),
      section("Budget",
        h("p", {}, j && j.usage
          ? j.usage.inputTokens.toLocaleString() + " in / " + j.usage.outputTokens.toLocaleString() + " out" +
            (j.usage.costKnown ? " ($" + j.usage.costUSD.toFixed(4) + ")" : "")
          : "nothing spent yet"),
        budget.length ? h("p", { class: "muted" }, "Limited to " + budget.join(" and ") + ".") : null,
        j && j.parent ? h("p", { class: "muted" }, "Shared with the agent that started it.") : null),
      section("Schedule", scheds.length === 0 ? h("p", { class: "muted" }, "It runs when you start it.")
        : h("ul", {}, scheds.map((sc) => h("li", {},
          h("a", { href: "#/schedules" }, sc.cron || "on a loop"),
          " " + sc.state + (sc.nextRun ? ", next " + fmtTime(sc.nextRun) : ""))))),
      section("Runs", mine.length === 0 ? h("p", { class: "muted" }, "No runs to show.")
        : h("ul", { class: "agent-runs" }, mine.slice(0, MAX_RUNS).map((k) => h("li", { class: "agent-run" },
          h("a", { href: agentHash(k) }, k.id),
          h("span", { class: "muted" }, " " + plainState(k.state) + (k.finished ? " " + fmtTime(k.finished) : "")))))));
  }

  function section(title, ...kids) {
    return h("section", { class: "agent-sec" }, h("h2", {}, title), ...kids.filter(Boolean));
  }
  function row(k, v) {
    return h("p", {}, h("b", {}, k + ": "), String(v));
  }

  function jobPath(j) {
    return "/api/runners/" + encodeURIComponent(j.runner) + "/jobs/" + encodeURIComponent(j.id);
  }

  async function loadConsole(j) {
    if (!j) {
      consoleText.textContent = "No run to read.";
      return;
    }
    try {
      const c = await api("GET", jobPath(j) + "/console");
      const atBottom = consoleText.scrollTop + consoleText.clientHeight >= consoleText.scrollHeight - 8;
      consoleText.textContent = c.text || "(nothing yet)";
      if (atBottom) consoleText.scrollTop = consoleText.scrollHeight;
    } catch (err) {
      consoleText.textContent = "Console unavailable: " + err.message;
    }
  }

  async function loadAsks(j) {
    if (!j) {
      asks.replaceChildren();
      return;
    }
    const d = await get(() => api("GET", "/api/approvals"), { approvals: [] });
    const mine = (d.approvals || []).filter((a) => a.jobId === j.id && a.runner === j.runner);
    asks.replaceChildren(...mine.map((a) => askCard(a)));
  }

  function askCard(a) {
    const decide = (approve) => async () => {
      if (approve && !confirm("Let the agent do this?\n\n" + a.method + " " + a.host + a.path)) return;
      try {
        await api("POST", "/api/runners/" + encodeURIComponent(a.runner) + "/approvals/" + encodeURIComponent(a.id),
          { approve: approve });
        say(approve ? "Approved: the agent continues." : "Denied: the agent is told no.");
        await loadAsks(known);
      } catch (err) {
        fail(err);
      }
    };
    return h("div", { class: "approval" },
      h("h2", {}, "It asks to: ", (a.actions || []).join(", ")),
      h("p", {}, h("code", {}, a.method + " " + a.host + a.path)),
      a.details && a.details.length > 0 && h("ul", {}, a.details.map((d) => h("li", {}, h("code", {}, d)))),
      h("p", { class: "muted" }, "It refuses itself at " + fmtTime(a.expires) + " if nobody decides."),
      h("div", { class: "actions" },
        h("button", { class: "primary", type: "button", onclick: decide(true) }, "Approve"),
        h("button", { class: "danger", type: "button", onclick: decide(false) }, "Deny")));
  }

  // runNow starts this harness again. It only starts what it can say the
  // runner will accept, and it shows the same explanation the harness page
  // shows before anything is confirmed.
  async function runNow(c) {
    const doc = await get(() => api("GET", "/api/harnesses/" + encodeURIComponent(harness)), null);
    if (!doc || !doc.yaml) {
      fail(new Error("The harness could not be read, so nothing was started."));
      return;
    }
    const where = await pickRunner(c);
    if (!where) return;
    if (!confirm("Start " + harness + " on " + where + "?\n\n" + ((c && c.explain) || []).join("\n"))) return;
    try {
      const r = await api("POST", "/api/runs", { runner: where, yaml: doc.yaml, confirmed: true });
      if (r.schedule) {
        say("Added schedule " + r.schedule + " on " + r.runner + ".");
        location.hash = "#/schedules";
        return;
      }
      say("Started.");
      location.hash = agentHash({ harness, runner: r.runner, id: r.id });
    } catch (err) {
      fail(err);
    }
  }

  // pickRunner says where the run would go: the runner that runs it now, or
  // the only reachable runner this harness fits. Where there is a real choice
  // it says so and starts nothing - where your agent runs is not a guess.
  async function pickRunner(c) {
    if (known && known.runner) return known.runner;
    const target = (c && c.target) || "";
    const all = (await get(() => api("GET", "/api/runners"), [])) || [];
    const fit = all.filter((x) => x.status && !x.status.killed && (!target || x.status.target === target));
    if (fit.length === 1) return fit[0].name;
    say(fit.length === 0
      ? "No reachable runner fits this harness (it is meant for " + (target || "an unknown target") +
        "), so nothing was started."
      : "More than one runner fits this harness (" + fit.map((x) => x.name).join(", ") +
        "). Start it from the harness page, where you choose which one.", true);
    return null;
  }

  async function stop(j) {
    try {
      await api("POST", jobPath(j) + "/cancel");
      say("Stopping...");
      await load();
    } catch (err) {
      fail(err);
    }
  }

  async function download(j) {
    try {
      const r = await api("POST", jobPath(j) + "/download");
      location.assign(r.url);
    } catch (err) {
      fail(err);
    }
  }

  return { root, load };
}
