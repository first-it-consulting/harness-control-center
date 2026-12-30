// Home: one question, one box, and the three choices that decide what the
// agent may touch. What it builds is a harness like any other - the same
// check endpoint and the same confirmation stand in front of it, so the
// easy path is not the unsafe one.

// WHEN are the ways an agent can be started: the choice, the cron behind it,
// and the words that say it in the confirmation. "Every morning" is not a
// contract; "07:00 UTC on the runner" is.
import { jobDot, problemItems, plainState, TERMINAL, why } from "./states.js";
import { dot } from "./components.js";
import { icon } from "./icons.js";
import { NO_AGE, fmtCompact, fmtNumber, jobsKept, money, noRuns } from "./format.js";
import { HOLDING, openSessions } from "./slots.js";

const WHEN = [
  ["once", "Once now", "", "Once now"],
  ["morning", "Every morning", "0 7 * * *", "Every morning (07:00 UTC on the runner)"],
  ["hourly", "Every hour", "0 * * * *", "Every hour (at :00 UTC on the runner)"],
  ["cron", "Custom cron", "", ""],
];

// EXAMPLES are the tasks a newcomer can copy: one click puts the sentence
// in the box, so the first run is a sentence that is known to work rather
// than a blank box and a guess.
const EXAMPLES = [
  "Read the failing checks from Monday morning and tell me what broke.",
  "Check my Proxmox nodes and write a short status report.",
  "Summarize a web page into a file.",
];

// FILLER are the words that make a name wander: an agent called
// "check-the-backups-every-day-please" is harder to find again than one
// called "check-the-backups".
const FILLER = new Set([
  "a", "an", "the", "for", "to", "of", "in", "on", "at", "me", "my", "and",
  "with", "from", "that", "this", "please", "now", "today", "daily", "every",
  "each", "day",
]);

// portOf is the port a model endpoint is answered on. An egress rule with no
// port allows 443, so 443 is left unwritten; any other port has to be named
// or the proxy would stop the very connection the model needs.
function portOf(url) {
  try {
    const u = new URL(url);
    if (u.port) return Number(u.port);
    return u.protocol === "https:" ? 443 : 80;
  } catch {
    return 443;
  }
}

// nameFrom turns the first words of the sentence into a harness name.
export function nameFrom(sentence) {
  // An apostrophe belongs to the word: "yesterday's" is one name part, not
  // two.
  const words = String(sentence).toLowerCase()
    .replace(/['’]/g, "")
    .replace(/[^a-z0-9\s-]/g, " ").split(/\s+/).filter(Boolean);
  let take = words.slice(0, 5);
  while (take.length > 1 && FILLER.has(take[take.length - 1])) take = take.slice(0, -1);
  // A word that carries dashes ("tree --version") joins into a run of
  // them; the name gets one dash between words, not three (hcc-vdt1).
  return (take.join("-").replace(/-+/g, "-").replace(/^-|-$/g, "").slice(0, 40)) || "agent";
}

// hostOf is the address a model endpoint lives at.
function hostOf(url) {
  try {
    return new URL(url).hostname;
  } catch {
    return "";
  }
}


// buildDoc is the harness the box describes, as the form document the
// Control Center's own encoder turns into YAML. Building a document instead
// of text keeps the safety promise in one language: the encoder, the parser
// and the policy engine are the ones already tested, and Home cannot write a
// file they would disagree about.
//
// It is deliberately small: the runtime's defaults, network only to the
// model's own address, and the only credential granted is the model's, which
// the proxy injects and the agent never sees. A harness that runs on a clock
// gets no session, because a run that waits for a person would hold its VM
// while the next one is already due.
export function buildDoc(o) {
  const host = hostOf(o.provider.url);
  const port = portOf(o.provider.url);
  const rule = { host };
  if (port !== 443) rule.ports = [port];
  const cron = o.when === "cron" ? o.cron.trim() : (WHEN.find((w) => w[0] === o.when) || [])[2] || "";
  const spec = {
    runtime: "claude-code",
    prompt: o.sentence,
    target: o.target,
    model: { name: o.model, endpoint: o.provider.url },
    permissions: { network: { egress: [rule] } },
  };
  if (o.provider.credential) {
    spec.model.credential = o.provider.credential;
    // The name of a secret, not the secret: the egress proxy adds it to the
    // request on the way out, so it never enters the sandbox.
    spec.permissions.credentials = [o.provider.credential];
  }
  // The connection's own declaration rides into the harness with the model,
  // so the rating's words follow it to every runner. It grants nothing:
  // the egress rule above is still all the agent may reach.
  if (o.provider.local) spec.model.local = true;
  if (o.provider.private) {
    // The model lives inside the person's own network. The allowlist still
    // holds to that one host; this only lets a private address through.
    spec.permissions.network.allowPrivateNetworks = true;
  }
  if (cron) {
    spec.trigger = { schedule: cron };
  } else {
    // An agent you start by hand is one you can keep talking to. The
    // timeout is written out, not left to a default, so the file says how
    // long its VM stays waiting.
    spec.session = { idleTimeout: "30m" };
  }
  return {
    apiVersion: "hcc/v1alpha1",
    // The spec's own kind, not the word the UI uses for it: the server
    // parses this literal (internal/spec), and #75's rename of the wording
    // once carried it along, so Home could not start anything.
    kind: "Harness",
    metadata: {
      name: nameFrom(o.sentence),
      description: o.sentence.trim().slice(0, 80),
    },
    spec,
  };
}

// computerActCard is the phone face's answer to a computer act: creating
// and editing harnesses happens on the computer, so the phone says so
// and points the way back, instead of offering a form whose every write
// the remote listener refuses.
export function computerActCard(deps) {
  const { h } = deps;
  return h("div", { class: "empty" },
    h("h1", {}, "Agents"),
    h("p", {}, "Creating and editing agents is done on your computer. From here you watch and steer them."),
    h("a", { class: "button primary", href: "#/agents" }, "All agents"));
}

// deviceHomeView is the paired device's Home. The create form is a computer
// act, so the device's front page is what the device CAN do: the runs that
// wait for a person or run now, each with the way in (its name) and the way
// out (End), and the recent runs below - the same rows and the same words
// the owner Home wears, minus the box. The blue box at the top says where
// the changes happen, so the page never reads as an empty computer page.
export function deviceHomeView(deps, opts) {
  const { h, api, say, fail } = deps;
  const root = opts.root;
  let jobs = [], jobsAnswer = null;
  let agents = [];
  const fmtWhen = deps.fmtWhen || ((s) => String(s || "").slice(0, 16));
  const box = h("div", { class: "info-box" },
    h("span", {}, "This device watches and steers agents. To create or change agents, use the computer the Control Center runs on."));
  const live = h("div", { class: "card" });
  const recent = h("div", { class: "card home-recent" });
  root.className = (root.className ? root.className + " " : "") + "home-root";
  root.replaceChildren(box, live, recent);

  // endJob is the same call the agent page's End button makes: the remote
  // listener allows steering, so a device may end a run from here.
  async function endJob(j) {
    try {
      await api("POST", "/api/runners/" + encodeURIComponent(j.runner)
        + "/jobs/" + encodeURIComponent(j.id) + "/end");
      say("Ended the run.");
    } catch (err) {
      fail(err);
      return;
    }
    await load();
  }

  function rowFor(j) {
    return h("div", { class: "home-wait-row" },
      dot(h, jobDot(j.state)),
      h("div", { class: "home-wait-text" },
        h("a", { class: "home-wait-name", href: "#/agent/" + encodeURIComponent(j.harness) }, j.harness),
        h("p", { class: "muted" }, plainState(j.state, j.limit) + " since " + fmtWhen(j.started || j.created))),
      h("div", { class: "home-decide" },
        h("button", { class: "home-end", type: "button", onclick: () => endJob(j) }, "End")));
  }

  function draw() {
    // The rows are the runs that hold a slot: the ones running now and the
    // ones waiting for a person. A finished run is news for the list
    // below, not a row here.
    const rows = jobs.filter((j) => HOLDING.has(j.state)).map(rowFor);
    live.replaceChildren(
      h("div", { class: "card-head" }, h("h2", {}, "Waiting or running")),
      rows.length === 0
        ? h("p", { class: "muted" }, noRuns(jobsAnswer, "Nothing is running right now."))
        : h("div", { class: "home-wait-list" }, ...rows));
    const runs = jobs.slice()
      .sort((x, y) => String(y.started || y.created || "").localeCompare(String(x.started || x.created || "")))
      .slice(0, 6);
    recent.replaceChildren(
      h("div", { class: "card-head" }, h("h2", {}, "Recent activity"),
        h("a", { class: "card-link", href: "#/runs" }, "All runs →")),
      runs.length === 0
        ? h("p", { class: "muted" }, noRuns(jobsAnswer, "No runs yet: the first one you start lands here."))
        : h("ul", { class: "home-recent-list" }, ...runs.map((j) => h("li", {},
          h("span", { class: "dot " + jobDot(j.state), "aria-hidden": "true" }),
          h("a", { href: "#/job/" + encodeURIComponent(j.runner) + "/" + encodeURIComponent(j.id) },
            j.harness || j.id),
          h("span", { class: "muted home-recent-detail" },
            [j.runner, plainState(j.state, j.limit)].filter(Boolean).join(" · ")),
          h("span", { class: "muted home-recent-time" }, fmtWhen(j.started || j.created))))));
  }

  async function load() {
    const [a, jb] = await Promise.allSettled([
      api("GET", "/api/agents"),
      api("GET", "/api/jobs"),
    ]);
    // A read that failed says nothing: what it said last stays on the page.
    if (a.status === "fulfilled") agents = (a.value && a.value.agents) || [];
    if (jb.status === "fulfilled") { jobs = jobsKept(jobs, jb.value); jobsAnswer = jb.value; }
    draw();
  }

  // set takes the answer the shell polls, so the rows stay true while the
  // page stands open, as the owner Home's cards do.
  function set(payload) {
    agents = ((payload && payload.agents) || []);
    draw();
  }

  return { root, load, set };
}

// confirmActions wires the confirmation dialog's three buttons. Start and
// Edit leave the dialog behind - the page navigates to the agent or
// harness page - so the dialog closes before the callback runs: a dialog
// left open covers the page it just navigated to (hcc-bihk). Back closes
// it too. close is the dialog's own close, so the wiring stays testable.
export function confirmActions(close, o) {
  return {
    onStart: () => { close(); o.onStart(); },
    onEdit: () => { close(); o.onEdit(); },
    onBack: () => close(),
  };
}

// confirmBody is the gate between a sentence and an agent that runs. What it
// may do comes from the policy engine's own check, in the engine's own words,
// and nothing that is not valid can be started from here.
export function confirmBody(deps, o) {
  const { h, badge } = deps;
  const c = o.check;
  const f = o.facts;
  // A check that failed carries no name of its own (the server could not
  // parse the document to read one), so the title falls back to the name
  // the page built the document with - never "undefined".
  const name = c.name || o.name || "";
  const reach = (c.reach && c.reach.hosts) || [];
  const reachText = reach.length === 0
    ? "nothing: it has no network"
    : reach.map((r) => r.host + ((r.ports || []).length > 0 ? " (ports " + r.ports.join(", ") + ")" : " (port 443)")).join(", ")
      + (c.reach.private ? ", including names on your own network" : "");
  const facts = [
    h("li", {}, "Runs on ", h("strong", {}, f.runner)),
    h("li", {}, "Model ", h("strong", {}, f.model + " (" + f.connection + ")")),
    h("li", {}, "It may reach ", h("strong", {}, reachText)),
    h("li", {}, "Budget ", h("strong", {},
      fmtNumber(Number(c.maxTokens || 0)) + " tokens, up to " + money(Number(c.maxCostUSD || 0)))),
    h("li", {}, "When ", h("strong", {}, f.whenText)),
  ];
  if (f.sessionText) facts.push(h("li", {}, f.sessionText));
  if ((c.supervises || []).length > 0) facts.push(h("li", {}, "It will supervise ", h("strong", {}, c.supervises.join(", "))));
  return h("div", {},
    h("h1", {}, (c.trigger ? 'Schedule "' : 'Start "') + name + (c.trigger ? '" on a schedule?' : '"?')),
    !c.valid && h("div", { class: "error-box" },
      h("p", {}, "Not valid yet, so it cannot be started."),
      h("ul", { class: "explain errors" }, problemItems(h, c.errors))),
    c.valid && h("p", { class: "home-risk" }, "Risk: ", badge(c.risk, c.risk)),
    (c.reasons || []).length > 0 && h("ul", { class: "explain" }, c.reasons.map((r) => h("li", {}, "Because it " + r))),
    h("ul", { class: "home-facts" }, ...facts),
    c.trigger && h("div", { class: "warn-box" },
      "This adds a schedule: the runner starts it again on its own, without anyone asking again, until you pause or delete it. Times are UTC on the runner."),
    h("details", { class: "home-all" },
      h("summary", {}, "All details"),
      h("ul", { class: "explain" }, (c.explain || []).map((l) => h("li", {}, l)))),
    // A model at a switched-off connection cannot answer: the box says
    // it in the same words the run answers with, and the Start button
    // stays off - the box carries the sentence, so no hover is needed.
    c.offConnection && h("div", { class: "warn-box" }, c.offWhy),
    h("div", { class: "actions" },
      h("button", {
        class: "primary home-start", type: "button", disabled: !c.valid || Boolean(c.offConnection),
        onclick: o.onStart,
      }, c.trigger ? "Add the schedule" : "Start"),
      h("button", { type: "button", onclick: o.onEdit }, "Edit details"),
      h("button", { type: "button", onclick: o.onBack }, "Back")));
}

// freeName is name, or the first name-2, name-3, … nobody has.
export function freeName(name, taken) {
  let free = name;
  for (let i = 2; taken.has(free); i++) free = name.slice(0, 63 - String(i).length - 1).replace(/-+$/, "") + "-" + i;
  return free;
}

// NOT_CHAT are the words in the names of models that do something else than
// talk: a server at home lists its speech, picture and search models beside
// the one an agent can work with.
const NOT_CHAT = /(audio|tts|asr|whisper|speech|diari[sz]|aligner|embed|bge-|rerank|flux|image|video|diffusion|ocr|music|sfx|3d\b)/i;

// firstModel is the model the box offers before anybody chose one: the one
// the newest run used, or else the first that sounds like it can talk. The
// first of the list alone once offered a newcomer a speech model.
export function firstModel(models, jobs) {
  const used = (jobs || []).slice().sort((a, b) => String(b.created).localeCompare(String(a.created)))
    .map((j) => j.model).find((m) => models.includes(m));
  return used || models.find((m) => !NOT_CHAT.test(m)) || models[0] || "";
}

export function homeView(deps, opts) {
  const { h, api, plural, openConfirm, go, say, fail } = deps;
  const root = opts.root;
  let runners = [];
  let providers = [];
  let models = [];
  let byName = {};
  let names = new Set();
  let fellBackFrom = "";
  let runnersFailed = false;
  let providersFailed = false;
  let agentsFailed = false;
  let busy = false;
  // What the three cards and the recent list read: the pending decisions,
  // the runs of today, and which runners are busy with one.
  let approvals = [];
  let jobs = [], jobsAnswer = null;
  let runsToday = 0;
  let okToday = 0;
  let failToday = 0;
  let curve = [];
  let busyRunners = new Set();
  const fmtTime = deps.fmtTime || ((s) => String(s || "").slice(0, 16));
  const fmtWhen = deps.fmtWhen || fmtTime;

  // The box wears no rows: the mockup's box is 78px until someone types, and
  // a rows attribute would make it taller than the mockup from the start.
  const box = h("textarea", {
    class: "home-box",
    placeholder: "Read the failing checks from Monday morning and tell me what broke.",
    "aria-label": "What should the agent do?",
  });
  const runnerSel = h("select", { "aria-label": "Which runner runs it" });
  const provSel = h("select", { "aria-label": "Which model connection it uses" });
  // The model is never a native select: its closed face would cut the name,
  // and a name a person cannot read is a name they cannot pick. The chip
  // wears the whole selected name (wrapping allowed) and the open list is
  // wide enough for the full names.
  const modelValue = { name: "" };
  const modelBtn = h("button", {
    type: "button", class: "chip-value model-value",
    "aria-haspopup": "listbox", "aria-expanded": "false",
    "aria-label": "Which model",
    onclick: () => setModelOpen(modelPop.hidden),
  });
  const modelPop = h("div", { class: "model-pop", role: "listbox", hidden: true });
  // When is not a native select either: a select is as wide as its longest
  // choice, so the caret would sit far from the value it follows. The chip
  // wears the chosen words and the open list holds the choices, exactly as
  // the Model chip does.
  const whenValue = { id: "once", label: "Once now" };
  const whenBtn = h("button", {
    type: "button", class: "chip-value when-value",
    "aria-haspopup": "listbox", "aria-expanded": "false",
    "aria-label": "When it runs",
    onclick: () => setWhenOpen(whenPop.hidden),
  });
  const whenPop = h("div", { class: "model-pop", role: "listbox", hidden: true });
  const cronBox = h("input", {
    type: "text", class: "home-cron", placeholder: "15 4 * * 1", hidden: true,
    "aria-label": "Cron expression, in UTC on the runner",
  });
  const create = h("button", {
    class: "primary home-create", type: "button", onclick: () => start(),
  }, icon("play", null, true), "Start");
  const chips = h("div", { class: "home-chips" });
  const cards = h("div", { class: "home-cards" });
  const recent = h("div", { class: "card home-recent" });

  // The box grows with what is typed: a resize handle on a prompt is a
  // handle nobody reaches for.
  const grow = () => {
    box.style.height = "auto";
    box.style.height = box.scrollHeight + "px";
  };
  box.addEventListener("input", grow);

  provSel.addEventListener("change", () => fillModels());

  // setWhenOpen opens and closes the When list; picking a choice closes it
  // again, and "Custom cron" is the one choice that shows the cron box.
  function setWhenOpen(open) {
    whenPop.hidden = !open;
    whenBtn.setAttribute("aria-expanded", open ? "true" : "false");
  }
  function drawWhenList() {
    whenBtn.textContent = whenValue.label;
    whenBtn.title = whenValue.label;
    whenPop.replaceChildren(...WHEN.map(([id, label]) => h("button", {
      type: "button", class: "pop-item" + (id === whenValue.id ? " on" : ""),
      role: "option", "aria-selected": id === whenValue.id ? "true" : "false",
      onclick: () => {
        whenValue.id = id;
        whenValue.label = label;
        cronBox.hidden = id !== "cron";
        setWhenOpen(false);
        drawWhenList();
      },
    }, label)));
  }
  drawWhenList();

  // setModelOpen opens and closes the model list; picking a name closes it
  // again, because the chip now wears the name and the list has done its job.
  function setModelOpen(open) {
    modelPop.hidden = !open;
    modelBtn.setAttribute("aria-expanded", open ? "true" : "false");
  }

  // drawModelList wears the chosen name on the chip and rebuilds the open
  // list around it, marking the one that is chosen.
  function drawModelList() {
    modelBtn.textContent = modelValue.name;
    modelBtn.title = modelValue.name;
    modelPop.replaceChildren(...models.map((m) => h("button", {
      type: "button", class: "pop-item" + (m === modelValue.name ? " on" : ""),
      role: "option", "aria-selected": m === modelValue.name ? "true" : "false",
      onclick: () => { modelValue.name = m; setModelOpen(false); drawModelList(); },
    }, m)));
  }

  // A chip is one choice in a pill: its name beside its control, and the
  // row wraps rather than cutting when the window is narrow. The small
  // triangle the mockup writes after every control.
  const caret = () => h("span", { class: "chip-caret", "aria-hidden": "true" }, "▾");
  const choice = (where, label, ...controls) => h("span", { class: "chip chip-" + where },
    h("span", { class: "chip-label" }, label), ...controls);

  const edit = h("button", {
    type: "button", onclick: () => go("#/new"),
    title: "Open the form, where every field is explained",
  }, "Edit details");
  // Start joins Edit details only once something can actually run: a button
  // that cannot do anything is not an offer, it is a trap.
  const actions = h("div", { class: "home-actions" }, edit);
  // What is missing before an agent can start, on a line of its own: a chip
  // holds a choice, and a whole sentence pressed into one runs into its edges.
  const note = h("p", { class: "home-note" });

  // The hero is one panel, as the mockup has it: the question, the sentence
  // that explains it, and one bordered box holding the textarea, the choices
  // and the way out under a divider. The examples sit under the panel, on
  // the page, because they are a shortcut and not part of the form.
  const boxWrap = h("div", { class: "home-boxwrap" },
    box,
    h("div", { class: "home-box-sep", "aria-hidden": "true" }),
    chips,
    note,
    actions);
  // The blocks stack with the mockup's 20px between them. The page container
  // (#view) already spaces its own children that way, but Home is wrapped in
  // a div of its own, so the stack is Home's to own.
  root.className = (root.className ? root.className + " " : "") + "home-root";
  root.replaceChildren(
    h("div", { class: "card home-hero" },
      h("h1", { class: "home-title" }, "What should an agent do?"),
      h("p", { class: "home-desc muted" },
        "Describe a task. It runs in its own sandbox and can only use what you allow. You see everything before it starts."),
      boxWrap,
      h("div", { class: "home-examples" },
        ...EXAMPLES.map((t) => h("button", {
          class: "idea", type: "button",
          onclick: () => { box.value = t; box.focus(); },
        }, t)))),
    cards,
    recent);

  async function load() {
    // One source that cannot be read must not take the page with it. A
    // broken models.yaml used to leave a heading and a box and nothing else;
    // now the choices that do work and the cards that do answer stay, and
    // what failed is said where it belongs.
    // The shell polls the same answer for the sidebar and the agent list.
    // When it already holds one, asking every runner again would only fan
    // the same work out twice.
    const seeded = (deps.agentsNow && deps.agentsNow()) || null;
    const [r, p, a, ap, jb] = await Promise.allSettled([
      api("GET", "/api/runners"),
      api("GET", "/api/providers"),
      seeded ? Promise.resolve(seeded) : api("GET", "/api/agents"),
      api("GET", "/api/approvals"),
      api("GET", "/api/jobs"),
    ]);
    runnersFailed = r.status === "rejected";
    providersFailed = p.status === "rejected";
    agentsFailed = a.status === "rejected";
    // A read that failed says nothing: what it said last stays on the page.
    if (ap.status === "fulfilled") approvals = (ap.value && ap.value.approvals) || [];
    if (jb.status === "fulfilled") { jobs = jobsKept(jobs, jb.value); jobsAnswer = jb.value; }
    readToday();
    // /api/runners answers with the list itself, not an object around it.
    const run = runnersFailed ? [] : r.value;
    runners = (Array.isArray(run) ? run : []).slice();
    const prov = providersFailed ? null : p.value;
    providers = ((prov && prov.providers) || []).filter((x) => !x.disabled);
    // The menu is keyed by runner name, not by target: two runners can
    // answer for the same target, and choosing one must not start the agent
    // on the other.
    byName = {};
    runnerSel.replaceChildren(...runners.map((x) => {
      const live = Boolean(x.status);
      if (live) byName[x.name] = { name: x.name, target: x.status.target };
      return h("option", { value: x.name, disabled: !live }, live ? x.name : x.name + " (does not answer)");
    }));
    provSel.replaceChildren(...providers.map((x) => h("option", { value: x.name }, x.name)));
    const pay = agentsFailed ? null : a.value;
    const agents = ((pay && pay.agents) || []);
    names = new Set(agents.map((x) => x.name));
    draw(agents, (pay && pay.today) || null, (pay && pay.errors) || {}, agentsFailed);
    drawRecent();
    await fillModels();
  }

  async function fillModels() {
    models = [];
    fellBackFrom = "";
    const wanted = provSel.value;
    // A connection that will not answer, or answers with nothing, is not a
    // reason to leave the page without a model: ask the others, in order, and
    // say whose models are being offered. A switched-off connection was never
    // put in the list, so it is never asked.
    const order = [wanted, ...providers.map((x) => x.name)].filter((n, i, all) => n && all.indexOf(n) === i);
    for (const name of order) {
      try {
        const d = await api("POST", "/api/providers/" + encodeURIComponent(name) + "/models");
        // A provider's own list shape comes through as it is: OpenAI-style
        // endpoints call it "id", others "name".
        const got = ((d && d.models) || [])
          .map((m) => (typeof m === "string" ? m : m.name || m.id))
          .filter(Boolean);
        if (got.length > 0) {
          models = got;
          if (name !== wanted) {
            provSel.value = name;
            fellBackFrom = wanted;
          }
          break;
        }
      } catch {
        // This one did not answer; the next may.
      }
    }
    if (!models.includes(modelValue.name)) modelValue.name = firstModel(models, jobs);
    drawModelList();
    drawChoices();
  }

  // The model is chosen, never typed: a newcomer should not have to know a
  // model's name, and a name that is wrong fails later, in a VM. Writing one
  // by hand stays possible - in the form, where every field is explained.
  function drawChoices() {
    const host = hostOf((chosenProvider() || {}).url || "");
    const blocks = [
      runnersFailed
        ? h("span", { class: "chip chip-runner" },
          h("span", { class: "chip-label" }, "Runs on"),
          h("span", { class: "muted" }, "the runners could not be read"))
        : runners.length ? choice("runner", "Runs on", runnerSel, caret()) : null,
      // A choice with nothing in it is not offered; the line below says what
      // to do about it.
      providers.length ? choice("provider", "Model connection", provSel, caret()) : null,
      // The mockup's order in every chip: the label, the name, the host in
      // small muted words, and the caret last - the caret is the end of the
      // sentence, never a word in the middle of it.
      models.length > 0
        ? choice("model", "Model", modelBtn, modelPop,
          host ? h("span", { class: "chip-host muted" }, "on " + host) : null,
          ...modelExtras(), caret())
        : null,
      choice("when", "When", whenBtn, whenPop, cronBox, caret()),
      // Home's agent gets no tools: the chip says so in plain words, like
      // every other chip value, and one press opens the form, where tools
      // are chosen from the runner's own catalog. A button, not a link: a
      // link would wear the accent blue the mockup does not write.
      h("button", {
        type: "button", class: "chip chip-tools",
        title: "The agent gets no tools unless you open the form and choose them.",
        onclick: () => go("#/new"),
      }, h("span", { class: "chip-label" }, "Tools"), h("span", { class: "chip-value" }, "none"), caret()),
    ];
    actions.replaceChildren(edit, ...(models.length > 0 ? [create] : []));
    chips.replaceChildren(...blocks.filter(Boolean));
    const missing = [
      ...(!runnersFailed && !runners.length ? ["No runner is set up yet. ", h("a", { href: "#/runners" }, "Add one on the Runners page"), ". "] : []),
      ...(models.length ? [] : modelHint()),
    ];
    note.hidden = !missing.length;
    note.replaceChildren(...missing);
  }

  // cardHead is a card's header, as the mockup has it: the words in caps on
  // the left, and the link that goes deeper on the right.
  function cardHead(title, href, link) {
    return h("div", { class: "card-head" },
      h("h2", {}, title),
      h("a", { class: "card-link", href: href }, link));
  }

  // The last draw's inputs, so a repaint that changes only one card's data
  // (the fleet answer repainting the RUNNERS card) does not lose what the
  // other cards were told.
  let lastDraw = null;
  function draw(agents, today, errors, unreadable) {
    lastDraw = { agents: agents, today: today, errors: errors, unreadable: unreadable };
    drawCards(agents, today, errors, unreadable);
  }

  function drawCards(agents, today, errors, unreadable) {
    if (unreadable) {
      cards.replaceChildren(
        h("div", { class: "card" }, h("h2", {}, "Waiting for you"),
          h("p", { class: "muted" }, "It cannot be told: the Control Center did not answer.")),
        h("div", { class: "card" }, h("h2", {}, "Today"),
          h("p", { class: "muted" }, "Today cannot be read.")),
        h("div", { class: "card" }, h("h2", {}, "Runners"),
          h("p", { class: "muted" }, "The runners could not be read.")));
      return;
    }
    // Every open session gets its own row: the count is the sessions and
    // not the agents, because two sessions of one agent are two slots held
    // and two sentences owed, and a person looking for one of them must
    // find it here. The name links to its page, the reason says what is
    // being asked, and the decision is one click away. Allow and Deny go
    // to the same endpoint the agent page uses, so an answer means the
    // same thing from here as from there, and hang off the session that
    // holds the approval.
    const open = openSessions(jobs);
    const waiting = agents.filter((x) => x.status === "needs_you");
    // The sessions are the rows when the jobs list can be read, and the
    // agents' own status is the fallback when it cannot: the card never
    // claims nothing waits while an agent says it does.
    const waitRows = open.length > 0
      ? open.map((j) => {
        const ask = pendingFor(j);
        // The card is about waiting for a person, so its rows wear the
        // sentence for that state; the job's own state sentence stays on
        // the runs, where the state is the subject.
        const reason = ask && ask.host
          ? "wants to reach " + ask.host + " — approve?"
          : why("needs_you") || "waits for a decision from you.";
        return h("div", { class: "home-wait-row" },
          dot(h, jobDot(j.state)),
          h("div", { class: "home-wait-text" },
            h("a", { class: "home-wait-name", href: "#/agent/" + encodeURIComponent(j.harness) }, j.harness),
            h("p", { class: "muted" }, reason)),
          ask
            ? h("div", { class: "home-decide" },
              h("button", { type: "button", onclick: () => answer(ask, false) }, "Deny"),
              h("button", { class: "primary", type: "button", onclick: () => answer(ask, true) }, "Allow"))
            : null);
      })
      : waiting.map((a) => {
        const ask = pendingFor(a);
        const reason = ask && ask.host
          ? "wants to reach " + ask.host + " — approve?"
          : why(a.jobState || a.status) || "waits for a decision from you.";
        return h("div", { class: "home-wait-row" },
          dot(h, jobDot(a.jobState || a.status)),
          h("div", { class: "home-wait-text" },
            h("a", { class: "home-wait-name", href: "#/agent/" + encodeURIComponent(a.name) }, a.name),
            h("p", { class: "muted" }, reason)),
          ask
            ? h("div", { class: "home-decide" },
              h("button", { type: "button", onclick: () => answer(ask, false) }, "Deny"),
              h("button", { class: "primary", type: "button", onclick: () => answer(ask, true) }, "Allow"))
            : null);
      });
    const owed = open.length || waiting.length;
    const silent = Object.keys(errors || {}).length > 0;
    const spendNum = today && today.known ? money(today.costUSD) : NO_AGE;
    const tokens = today && today.tokens > 0 ? fmtCompact(today.tokens) + " tokens" : "";
    const spendSub = !today || !today.known
      ? "a model has no price" + (tokens ? " · " + tokens : "")
      : (tokens || "no tokens counted");
    cards.replaceChildren(
      h("div", { class: "card" },
        cardHead(owed
          ? h("span", {}, "Waiting for you ",
            h("span", { class: "muted" }, "· " + owed + (owed === 1 ? " session" : " sessions")))
          : "Waiting for you", "#/agents", "All →"),
        waitRows.length > 0
          ? h("div", { class: "home-wait-list" }, ...waitRows)
          : h("p", { class: "muted" }, "Nothing waits for you.")),
      h("div", { class: "card" },
        cardHead("Today", "#/dashboard", "Dashboard →"),
        h("div", { class: "home-stats" },
          h("div", { class: "home-stat" },
            h("span", { class: "home-stat-label" }, "Runs"),
            h("div", { class: "home-stat-num" }, String(runsToday)),
            h("div", { class: "home-stat-sub" },
              h("span", { class: "good" }, okToday + " ok"),
              failToday > 0 ? h("span", { class: "bad" }, " · " + failToday + " failed") : null)),
          h("div", { class: "home-stat" },
            h("span", { class: "home-stat-label" }, "Spent"),
            h("div", { class: "home-stat-num" }, spendNum),
            h("div", { class: "home-stat-sub muted" }, spendSub))),
        sparkline(curve, new Date().getHours()),
        silent
          ? h("p", { class: "muted" }, "A runner did not answer, so its runs are not in this.")
          : null),
      h("div", { class: "card" },
        cardHead("Runners", "#/runners", "Setup →"),
        runners.length === 0
          ? h("p", { class: "muted" }, "The runners could not be read.")
          : h("div", { class: "home-runner-list" }, ...runners.map((x) => {
            const live = Boolean(x.status);
            // A stopped runner is a decision still in force: the red dot
            // and the word "stopped". A green "busy" here would read as
            // health while the kill switch holds its jobs.
            const stopped = live && Boolean(x.status.killed);
            return h("div", { class: "home-runner-row" },
              dot(h, !live || stopped ? "r" : "g"),
              h("span", { class: "home-runner-name" }, x.name),
              h("span", { class: "muted home-runner-state" },
                !live ? "not answering" : stopped ? "stopped" : busyRunners.has(x.name) ? "busy" : "idle"));
          }))));
  }

  // pendingFor is the decision waiting on an agent, if there is one.
  // pendingFor finds the approval a run holds: an agent carries its newest
  // job's id, a job carries its own, and the approval names both.
  function pendingFor(a) {
    const id = a.job || a.id;
    return approvals.find((x) => x.jobId === id && x.runner === a.runner) || null;
  }

  // answer decides one approval: the same call the agent page makes, and
  // the same words in the toast, so the two places cannot disagree.
  async function answer(ask, approve) {
    try {
      await api("POST", "/api/runners/" + encodeURIComponent(ask.runner)
        + "/approvals/" + encodeURIComponent(ask.id), { approve: approve });
      say(approve ? "Approved: the agent continues." : "Denied: the agent is told no.");
    } catch (err) {
      fail(err);
      return;
    }
    await load();
  }

  // readToday reads today's runs out of the jobs the Control Center already
  // answers with: the count, the curve of them by hour, and the runners
  // busy with one.
  function readToday() {
    const start = new Date();
    start.setHours(0, 0, 0, 0);
    const at = (j) => {
      const t = new Date(j.started || j.created || 0);
      return Number.isNaN(t.getTime()) ? null : t;
    };
    const today = jobs.filter((j) => {
      const t = at(j);
      return t !== null && t >= start;
    });
    runsToday = today.length;
    okToday = today.filter((j) => j.state === "succeeded").length;
    failToday = today.filter((j) => ["failed", "timed_out", "over_budget", "cancelled"].includes(j.state)).length;
    const buckets = new Array(24).fill(0);
    for (const j of today) buckets[at(j).getHours()]++;
    curve = buckets;
    busyRunners = new Set(today
      .filter((j) => !TERMINAL.has(j.state) && j.runner)
      .map((j) => j.runner));
  }

  // sparkline is the small curve of today's runs by hour: one polyline over
  // the day's buckets, scaled between the day's lowest and highest hour with
  // 4px of air above and below, no axes, because the number beside it says
  // what the shape only suggests. A day with fewer than two busy hours has
  // no shape to draw: it wears a flat line at the bottom instead of a drop
  // that reads as a failure. The line starts at x=0 of the card and runs to
  // its edge, as the mockup's does.
  function sparkline(counts, nowHour) {
    const NS = "http://www.w3.org/2000/svg";
    const w = 200;
    const hgt = 40;
    const pad = 4;
    // Only the hours that have happened: a run cannot have happened in an
    // hour that has not come, and drawing the rest of the day as zero would
    // end the curve in a cliff that reads as a failure.
    const day = counts.slice(0, Math.min(counts.length, nowHour + 1));
    const n = day.length;
    const busy = day.filter((c) => c > 0).length;
    const lo = Math.min(...day);
    const hi = Math.max(...day);
    const span = hi - lo;
    const flat = busy < 2 || span === 0 || n < 2;
    const y = (c) => flat ? hgt - pad : hgt - pad - ((c - lo) / span) * (hgt - pad * 2);
    const svg = document.createElementNS(NS, "svg");
    svg.setAttribute("class", "spark");
    svg.setAttribute("viewBox", "0 0 " + w + " " + hgt);
    svg.setAttribute("preserveAspectRatio", "none");
    svg.setAttribute("aria-hidden", "true");
    const line = document.createElementNS(NS, "polyline");
    line.setAttribute("fill", "none");
    line.setAttribute("stroke", "currentColor");
    line.setAttribute("points", flat
      ? "0," + (hgt - pad) + " " + w + "," + (hgt - pad)
      : day.map((c, i) => (i * (w / (n - 1))).toFixed(1) + "," + y(c).toFixed(1)).join(" "));
    svg.append(line);
    return svg;
  }

  // drawRecent is the last few runs, newest first: the page's answer to
  // "what has been happening?".
  function drawRecent() {
    const rows = jobs.slice()
      .sort((x, y) => String(y.started || y.created || "").localeCompare(String(x.started || x.created || "")))
      .slice(0, 6);
    recent.replaceChildren(
      cardHead("Recent activity", "#/runs", "All runs →"),
      rows.length === 0
        ? h("p", { class: "muted" }, noRuns(jobsAnswer, "No runs yet: the first one you start lands here."))
        : h("ul", { class: "home-recent-list" }, ...rows.map((j) => h("li", {},
          h("span", { class: "dot " + jobDot(j.state), "aria-hidden": "true" }),
          h("a", { href: "#/job/" + encodeURIComponent(j.runner) + "/" + encodeURIComponent(j.id) },
            j.harness || j.id),
          h("span", { class: "muted home-recent-detail" }, recentDetail(j)),
          h("span", { class: "muted home-recent-time" }, recentWhen(j))))));
  }

  // recentDetail is the quiet line beside a run's name: where it ran and how
  // it ended, or the error that ended it.
  function recentDetail(j) {
    if (j.error) return j.error;
    const bits = [j.runner, plainState(j.state, j.limit)].filter(Boolean);
    if (j.usage && j.usage.tokens > 0) bits.push(j.usage.tokens >= 1000
      ? Math.round(j.usage.tokens / 1000) + "k tokens"
      : j.usage.tokens + " tokens");
    return bits.join(" · ");
  }

  // recentWhen is the clock beside a run: "now" while it is still fresh, the
  // clock otherwise, in the format the rest of the app uses.
  function recentWhen(j) {
    const t = new Date(j.started || j.created || 0);
    if (!Number.isNaN(t.getTime()) && Date.now() - t.getTime() < 2 * 60e3) return "now";
    return fmtWhen(j.started || j.created);
  }

  // Said out loud when the models on offer did not come from the connection
  // that was chosen: whose models these are, and which one stayed silent.
  function modelExtras() {
    if (!fellBackFrom) return [];
    return [h("span", { class: "muted chip-note" },
      "Models from " + provSel.value + ": " + fellBackFrom + " did not list any.")];
  }

  // Why nothing can be chosen, in the words a person can act on.
  function modelHint() {
    const form = h("a", { href: "#/new" }, "write the agent in the form");
    if (providersFailed) {
      return ["The model connections could not be read, so no model can be chosen. ",
        h("a", { href: "#/models" }, "The Models page"), " says what is wrong with them."];
    }
    if (providers.length === 0) {
      return ["No model connection is set up yet. ", h("a", { href: "#/models" }, "Add one on the Models page"), ", or ", form, "."];
    }
    if (providers.length > 1) {
      return ["This connection did not list its models, so none can be chosen. Pick ",
        h("em", {}, "another connection"), " above, or ", form, "."];
    }
    return ["This connection did not list its models, so none can be chosen. ",
      h("a", { href: "#/models" }, "Check it on the Models page"), ", or ", form, "."];
  }

  function chosenProvider() {
    return providers.find((x) => x.name === provSel.value) || providers[0];
  }

  function whenText(doc) {
    if (!doc.spec.trigger) return "Once now";
    const row = WHEN.find((w) => w[0] === whenValue.id);
    const cron = doc.spec.trigger.schedule;
    if (row && row[3] && whenValue.id !== "cron") return row[3];
    return 'Custom cron "' + cron + '" (UTC on the runner)';
  }

  async function start() {
    // One encode at a time: two in flight could leave the dialog showing an
    // earlier sentence's file while the box holds a later one.
    if (busy) return;
    const sentence = box.value.trim();
    if (!sentence) {
      say("Write what the agent should do first.", true);
      box.focus();
      return;
    }
    const picked = byName[runnerSel.value];
    if (!picked) {
      say("No runner answers, so nothing can start. Add one on the Runners page.", true);
      return;
    }
    const provider = chosenProvider();
    if (!provider) {
      say("Add a model connection on the Models page first, then come back here.", true);
      return;
    }
    const model = modelValue.name.trim();
    if (!model) {
      say("This connection did not list its models, so Home cannot choose one.", true);
      return;
    }
    const doc = buildDoc({
      sentence,
      target: picked.target,
      provider,
      model,
      when: whenValue.id,
      cron: cronBox.value,
    });
    // The name comes from the first words, so two similar sentences collide.
    // Overwriting an agent nobody is looking at is not a fair trade, and
    // sending the person back to reword the sentence is none either: the next
    // free number does, and the question below shows the name.
    doc.metadata.name = freeName(doc.metadata.name, names);
    busy = true;
    let enc;
    try {
      // The Control Center writes the YAML and checks it, so what is shown
      // below is the file that would be saved.
      enc = await api("POST", "/api/harness/encode", { doc });
    } catch (err) {
      busy = false;
      fail(err);
      return;
    }
    busy = false;
    openConfirm(enc.check, {
      // The document's own name: a check that failed carries none.
      name: doc.metadata.name,
      facts: {
        runner: picked.name,
        target: picked.target,
        model,
        connection: provider.name,
        whenText: whenText(doc),
        sessionText: doc.spec.session
          ? "It stays reachable for 30m after each turn, so you can keep talking to it."
          : "",
      },
      onStart: () => saveAndRun(enc.yaml, enc.check, picked),
      onEdit: () => saveAndEdit(enc.yaml, enc.check),
    });
  }

  // The library is saved with PUT: the harness names itself in its metadata.
  // replaces "" says it is a new one: an agent of that name made meanwhile,
  // in another tab or by the CLI, is refused instead of written over.
  async function save(yaml) {
    await api("PUT", "/api/harnesses", { yaml, replaces: "" });
  }

  async function saveAndRun(yaml, c, picked) {
    try {
      await save(yaml);
    } catch (err) {
      fail(err);
      return;
    }
    try {
      const body = { runner: picked.name, yaml, confirmed: true };
      // The list the person read travels with the run; a changed library
      // is refused, not silently taken along.
      if (c.supervising) body.supervises = (c.supervises || []).slice();
      await api("POST", "/api/runs", body);
      go("#/agent/" + encodeURIComponent(c.name));
    } catch (err) {
      if (err && err.data && err.data.needPassword) {
        // Its credentials are copied to the runner first, which may need a
        // password this page has no field for.
        say("Its credentials are copied to the runner first and that needs your password: " +
          "start it from the agent page, which asks for it.", true);
        return;
      }
      // The file is in the library now; say so, or it is a mystery later.
      say("Saved as " + c.name + ", but it did not start: " +
        (err && err.message ? err.message : "the runner refused it") +
        " — you can start it from its page.", true);
    }
  }

  async function saveAndEdit(yaml, c) {
    try {
      await save(yaml);
      go("#/harness/" + encodeURIComponent(c.name));
    } catch (err) {
      fail(err);
    }
  }

  // set takes the answer the shell polls, so the two cards and the names
  // that are already taken stay true while the page stands open.
  function set(payload) {
    const agents = ((payload && payload.agents) || []);
    names = new Set(agents.map((x) => x.name));
    draw(agents, (payload && payload.today) || null, (payload && payload.errors) || {}, false);
  }

  // setRunners takes the fleet answer the shell polls too: the RUNNERS card
  // follows the kill switch while the page stands open, instead of wearing
  // the state the page was opened with until it is opened again.
  function setRunners(list) {
    if (!Array.isArray(list)) return;
    runners = list.slice();
    if (lastDraw) drawCards(lastDraw.agents, lastDraw.today, lastDraw.errors, lastDraw.unreadable);
  }

  return { root, load, set, setRunners };
}
