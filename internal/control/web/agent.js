// One page per agent: what this run is, whether it waits for you, what it
// may touch, what it spent, and what else it has run.
//
// The frame is the same whether the run is a live session or a job that came
// and went: only the middle changes - the conversation, or the console and
// what it handed back. Approvals that belong to this run are decided here,
// not in a banner somewhere else, because the question is about this run.

import { TERMINAL, plainState } from "./states.js";
import { tip } from "./shell.js";
import { ask, approvalQuestion, cancelQuestion } from "./ask.js";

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
// Our own marker lines are dropped from what is shown - including the
// agent's stderr lines, which init streams between the markers prefixed
// HCC-STDERR - ; the technical log keeps every line, so nothing is lost -
// and an agent that prints a marker of ours can only shorten what this
// block shows, never what the log holds. Exported for the test.
export function agentAnswer(text) {
  const lines = String(text || "").split("\n");
  const begin = lines.findIndex((l) => l.includes("HCC-RESULT-BEGIN"));
  if (begin < 0) return "";
  const rest = lines.slice(begin + 1);
  const end = rest.findIndex((l) => l.includes("HCC-RESULT-END") || l.includes("HCC-RESULT-ERROR"));
  return (end < 0 ? rest : rest.slice(0, end))
    .filter((l) => !isMarkerLine(l))
    .join("\n").trim();
}

// deadLink is what an old address shows when the run behind it cannot be
// read: the name of what is missing and a way back, instead of an empty page.
export function deadLink(deps, opts) {
  const { h } = deps;
  const root = opts.root;
  root.replaceChildren(h("div", { class: "empty" },
    h("h1", {}, "That run cannot be read"),
    h("p", {}, "Nothing answers for run ", h("code", {}, opts.id), " on ", h("code", {}, opts.runner), "."),
    h("p", { class: "muted" }, "The runner may be switched off, the run may be older than what it keeps, " +
      "or the address may be mistyped."),
    h("a", { class: "button primary", href: "#/runs" }, "All runs"),
    " ", h("a", { class: "button", href: "#/agents" }, "All agents")));
  return root;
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
  const { h, api, fail, badge, say, fmtTime, fmtBytes, plural, sessionView, remote, confirmRun } = deps;
  const { harness, root } = opts;
  let { runner, id } = opts;

  const top = h("div", { class: "agent-top" });
  // The switched-off-connection sentence, once, under the actions.
  const offWarn = h("div", {});
  const asks = h("div", { class: "agent-asks" });
  const middle = h("div", { class: "agent-main" });
  const panel = h("div", { class: "agent-panel" });
  // On a phone the right panel becomes a bottom sheet: a Details button
  // opens it over a scrim, and the conversation stays full screen below.
  const sheetScrim = h("div", { class: "sheet-scrim", "aria-hidden": "true", hidden: true,
    onclick: () => setSheet(false) });
  let sheetOpen = false;
  if (remote) {
    // On a phone the panel is a dialog over the page: readers are told
    // so, and Escape is the way back out.
    panel.setAttribute("role", "dialog");
    panel.setAttribute("aria-modal", "true");
    panel.setAttribute("aria-label", "Agent details");
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && sheetOpen) setSheet(false);
    });
  }
  function setSheet(on) {
    sheetOpen = on;
    panel.className = "agent-panel" + (on ? " sheet-open" : "");
    sheetScrim.hidden = !on;
    detailsBtn.textContent = on ? "Close details" : "Details";
    detailsBtn.setAttribute("aria-expanded", on ? "true" : "false");
  }
  const detailsBtn = h("button", {
    class: "details-button", type: "button", "aria-expanded": "false",
    onclick: () => setSheet(!sheetOpen),
  }, "Details");
  // On a phone the conversation is the page: the pending approval reads
  // as the last message of the conversation, not as a header over it.
  root.replaceChildren(top, offWarn,
    h("div", { class: "agent-split" },
      h("div", { class: "agent-col" }, remote ? [middle, asks] : [asks, middle]), panel),
    sheetScrim);

  const consoleText = h("pre", { class: "console" }, "Loading...");
  let sessionMounted = null;   // the conversation is mounted once and keeps itself current
  let known = null;            // the last job we managed to read
  let scheds = [];             // this harness's schedules, fetched with the rest

  let busy = false;

  // load reads the page again. One at a time: a runner that answers slower
  // than the poll must not stack loads up behind it, or their answers arrive
  // out of order and the console flickers back to an older one.
  async function load() {
    if (busy) return;
    busy = true;
    try {
      await loadOnce();
    } finally {
      busy = false;
    }
  }

  // settled: the run is over and is not a session, so there is nothing left
  // to watch. app.js stops the poll then - a page left open on last month's
  // run should not keep asking every runner twice a second.
  function settled() {
    return Boolean(known) && TERMINAL.has(known.state) && !known.session;
  }

  async function loadOnce() {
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
    const acts = [];
    if (c && c.valid && c.trigger) {
      // Starting a harness with a trigger adds a schedule or a loop: the
      // runner runs it again on its own, without asking. That needs the
      // explicit "I want it unattended" confirmation, which the harness page
      // asks for - so this page points there instead of asking a yes/no.
      acts.push(h("a", {
        class: "button primary", href: "#/harness/" + encodeURIComponent(harness),
        title: c.trigger === "loop"
          ? "This harness runs several times in a row on its own. The harness page asks you to confirm that."
          : "This harness runs again and again on its own. The harness page asks you to confirm that.",
      }, c.trigger === "loop" ? "Add the loop" : "Add the schedule"));
    } else if (c && c.valid && c.offConnection) {
      // Its model's connection is switched off: the run would be
      // refused, so the button is off and the sentence is said out
      // loud below, not hidden in a hover.
      acts.push(h("button", { class: "primary", type: "button", disabled: true }, "Run now"));
    } else if (c && c.valid && c.offConnection) {
      // The button stays off for the disabled click too; runNow re-reads
      // and would refuse again, but nothing should even be asked.
      acts.push(h("button", { class: "primary", type: "button", disabled: true }, "Run now"));
    } else {
      acts.push(h("button", { class: "primary", type: "button", onclick: () => runNow() }, "Run now"));
    }
    if (!remote) acts.push(h("a", { class: "button", href: "#/harness/" + encodeURIComponent(harness) }, "Edit"));
    acts.push(detailsBtn);
    if (!done && j) acts.push(h("button", { class: "danger", type: "button", onclick: () => stop(j) }, "Cancel run"));
    top.replaceChildren(
      h("div", {}, h("h1", {}, harness),
        h("p", { class: "muted" }, j
          ? plainState(state) + " - run " + j.id + (j.runner ? " on " + j.runner : "") +
            (j.started ? ", started " + fmtTime(j.started) : "")
          : "Nothing has run yet, or no runner answered.")),
      h("div", { class: "actions" }, ...acts));
    // Said out loud under the actions, where a phone reads it too.
    // A disabled button's tooltip is shown by no browser and read by no
    // phone - the sentence lives in this box, next to the button.
    offWarn.replaceChildren(...(c && c.valid && c.offConnection
      ? [h("div", { class: "warn-box" }, c.offWhy, " ",
        h("a", { href: "#/models" }, "Switch it on in Settings > Connections"))]
      : []));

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
        middle.replaceChildren(sessionView({ h, api, fail, badge, fmtTime, remote }, path, j));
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

  async function endFromSheet(j) {
    if (!(await ask("End this session? The agent is closed and the job finishes with its results."))) return;
    try {
      await api("POST", jobPath(j) + "/end");
      say("The session is ending.");
    } catch (err) {
      fail(err);
    }
  }

  function drawPanel(c, j, mine, scheds) {
    const hasCheck = Boolean(c) && c.valid;
    const unknown = h("p", { class: "muted" }, "Cannot tell: the stored harness could not be read.");
    const reach = (hasCheck && c.reach) || { hosts: [] };
    const hosts = reach.hosts || [];
    const budget = [];
    if (hasCheck && c.maxCostUSD) budget.push("$" + c.maxCostUSD.toFixed(2));
    if (hasCheck && c.maxTokens) budget.push(plural(c.maxTokens, "token"));
    panel.replaceChildren(
      // Said once, at the top: the panel describes the harness as it is
      // stored now, which someone may have edited while this run was going.
      h("p", { class: "agent-note muted" },
        "What the stored harness says now, not what this run was given."),
      section("Environment",
        row("Runner", (j && j.runner) || "unknown"),
        hasCheck && c.target && c.target !== (j && j.runner) ? row("Meant for", c.target) : null,
        row("Model", (j && j.model) || "not known until a run reports it"),
        j && j.supervisor ? row("Supervised by", j.supervisor) : null,
        hasCheck && c.risk ? row("Risk", badge(c.risk, c.risk, c.risk)) : null),
      section("May reach",
        !hasCheck ? unknown
          : hosts.length === 0 ? h("p", { class: "muted" }, "It has no network.")
          // The port is nearly always 443, so it rides on the explanation
          // rather than in the middle of every line.
          : h("ul", { class: "agent-hosts" }, hosts.map((host) => tip(h("li", {
            class: "agent-host",
          }, host.host), "It may connect to " + host.host + " on port " +
            (host.ports || [443]).join(", ") + ", and to nothing else it does not name."))),
        hasCheck && reach.private ? h("p", { class: "muted" }, "It may also reach machines on your own network.") : null),
      section("Budget",
        h("p", {}, j && j.usage
          ? j.usage.inputTokens.toLocaleString() + " in / " + j.usage.outputTokens.toLocaleString() + " out" +
            (j.usage.costKnown ? " ($" + j.usage.costUSD.toFixed(4) + ")" : "")
          : "nothing spent yet"),
        budget.length ? h("p", { class: "muted" }, "Limited to " + budget.join(" and ") +
          // The cost cap only bites where the runner knows what the model
          // costs; saying "limited to $2.50" alone would promise more.
          (hasCheck && c.maxCostUSD ? " (the cost cap applies to models the runner has a price for)" : "") + ".") : null,
        j && j.parent ? h("p", { class: "muted" }, "Shared with the agent that started it.") : null),
      // A supervisor decides its agents' gates only while a person lets it.
      // The count is its own limit, written on the job when it started.
      ...(j && j.supervise && j.supervise.maxPerDay ? [section("Approving",
        h("p", {}, "Approved in the last day: " + approvedToday(j.supervise) +
          " of " + j.supervise.maxPerDay + "."),
        j.supervise.approveRevoked
          ? h("p", {}, "Approving was taken away: only you can answer its agents' requests now.")
          : settled() ? null : h("p", {},
            h("button", { class: "danger", type: "button", onclick: () => takeAway(j) }, "Take away approving"),
            h("span", { class: "muted" }, " It cannot decide any more; only you can answer its agents.")))] : []),
      section("Schedule", scheds.length === 0 ? h("p", { class: "muted" }, "It runs when you start it.")
        : h("ul", {}, scheds.map((sc) => h("li", {},
          h("a", { href: "#/schedules" }, sc.cron || "on a loop"),
          " " + sc.state + (sc.nextRun ? ", next " + fmtTime(sc.nextRun) : ""),
          // Same warning as the Schedules page: this one will fail. A
          // finished schedule can not fire again, so it stays quiet.
          sc.offConnection && sc.state !== "finished"
            ? h("div", { class: "small" }, badge("will fail: connection switched off", "failed", "off"))
            : null)))),
      // A phone's reply row carries no End session; this is where it lives
      // instead, with the rest of what the run is.
      ...(remote && j && j.session && !TERMINAL.has(j.state) ? [section("Session",
        h("p", {},
          h("button", { class: "button", type: "button", onclick: () => endFromSheet(j) }, "End session"),
          h("span", { class: "muted" }, " The agent is closed and the job finishes with its results.")))] : []),
      section("Runs", mine.length === 0 ? h("p", { class: "muted" }, "No runs to show.")
        : h("ul", { class: "agent-runs" }, mine.slice(0, MAX_RUNS).map((k) => h("li", { class: "agent-run" },
          h("a", { href: agentHash(k) }, k.id),
          h("span", { class: "muted" }, " " + plainState(k.state) + (k.finished ? " " + fmtTime(k.finished) : "")))))));
  }

  function section(title, ...kids) {
    return h("section", { class: "agent-sec" }, h("h2", {}, title), ...kids.filter(Boolean));
  }
  function row(k, v) {
    // The value may be a node (the risk badge); only plain values are
    // stringified, or a badge would arrive as "[object Object]".
    return h("p", { class: "agent-row" }, h("b", {}, k + ": "), v && v.nodeType ? v : String(v));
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
    const [d, dd] = await Promise.all([
      get(() => api("GET", "/api/approvals"), { approvals: [] }),
      get(() => api("GET", "/api/approvals/decisions"), { decisions: [] }),
    ]);
    const mine = (d.approvals || []).filter((a) => a.jobId === j.id && a.runner === j.runner);
    const done = (dd.decisions || [])
      .filter((a) => a.jobId === j.id && a.runner === j.runner)
      .slice(-3).reverse();
    asks.replaceChildren(...mine.map((a) => askCard(a)), ...done.map(decidedRow));
  }

  function askCard(a) {
    const decide = (approve) => async () => {
      if (!(await ask(approvalQuestion(a, approve)))) return;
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

  // decidedRow names who answered a gate of this run, and why. A supervisor
  // deciding for another agent is exactly the thing a person reads back.
  function decidedRow(a) {
    return h("p", { class: "muted agent-decided" },
      (a.approved ? "Approved" : "Denied") + " by " + a.decidedBy +
      (a.reason ? ": " + a.reason : "") + ".");
  }

  // approvedToday counts the supervisor's approvals still inside its rolling
  // day. The runner counts the same way when it spends the budget; this is
  // the same record, read out.
  function approvedToday(sup) {
    const day = 24 * 3600 * 1000;
    const now = Date.now();
    return (sup.approvalsAt || []).filter((t) => now - new Date(t).getTime() < day).length;
  }

  async function takeAway(j) {
    if (!(await ask("Take approving away from this supervisor?\n\n" +
      "It cannot decide its agents' requests any more - only you can answer them, until this run ends."))) return;
    try {
      await api("POST", jobPath(j) + "/revoke-approve");
      say("Approving taken away: only you can answer its agents now.");
      await loadOnce();
    } catch (err) {
      fail(err);
    }
  }

  // runNow starts this harness again. It only starts what it can say the
  // runner will accept, and it shows the same explanation the harness page
  // shows before anything is confirmed.
  async function runNow() {
    // Read again, here, now: what is confirmed has to be what is about to
    // run, not what a poll fetched two seconds ago.
    let doc;
    try {
      doc = await api("GET", "/api/harnesses/" + encodeURIComponent(harness));
    } catch {
      doc = null;
    }
    // The phone never receives the stored YAML (it starts by name), so it
    // must not demand it here; the desktop confirms exactly the text it read.
    if (!doc || !doc.check || !doc.check.valid || (!remote && !doc.yaml)) {
      say("The stored harness could not be read, or is not valid, so nothing was started.", true);
      return;
    }
    if (doc.check.trigger) {
      say("This harness runs on its own; add its schedule from the harness page, where you confirm that.", true);
      return;
    }
    // Read again means: the connection switch may have moved since the
    // page was drawn. The run would refuse; say it instead of asking.
    if (doc.check.offConnection) {
      say(doc.check.offWhy, true);
      return;
    }
    const where = await pickRunner(doc.check);
    if (!where) return;
    if (remote && doc.check.supervising) {
      say("Supervisors are started from your computer, where the whole agent list can be confirmed.", true);
      return;
    }
    // The confirmation is the structured dialog (runconfirm.js), not one
    // plain block of the engine's lines: what the person reads is what
    // the engine said, grouped and with its warnings at the top.
    if (!(await confirmRun(doc.check, { runner: where, supervises: (doc.check.supervises || []).slice() }))) return;
    try {
      // From a phone the run names the saved harness and the Control
      // Center loads the file itself; from the desktop the confirmed
      // text is sent as read.
      const body = remote
        ? { name: harness, runner: where, confirmed: true }
        : { runner: where, yaml: doc.yaml, confirmed: true };
      // What starts must be what the confirmation named: a supervisor's
      // run carries that list, and the Control Center refuses if the
      // library changed since.
      if (doc.check.supervising) body.supervises = (doc.check.supervises || []).slice();
      const r = await api("POST", "/api/runs", body);
      if (r.schedule) {
        say("Added schedule " + r.schedule + " on " + r.runner + ".");
        location.hash = "#/schedules";
        return;
      }
      say("Started.");
      location.hash = agentHash({ harness, runner: r.runner, id: r.id });
    } catch (err) {
      if (err && err.data && err.data.needPassword) {
        // Its credentials are copied to the runner first, which may need a
        // password this page does not have a field for.
        say("Its credentials are copied to the runner first and that needs your password: " +
          "start it from the harness page, which asks for it.", true);
        return;
      }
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
    if (!(await ask(cancelQuestion))) return;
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

  return { root, load, settled };
}
