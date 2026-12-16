// Home: one question, one box, and the three choices that decide what the
// agent may touch. What it builds is a harness like any other - the same
// check endpoint and the same confirmation stand in front of it, so the
// easy path is not the unsafe one.

// WHEN are the ways an agent can be started: the choice, the cron behind it,
// and the words that say it in the confirmation. "Every morning" is not a
// contract; "07:00 UTC on the runner" is.
import { problemItems } from "./states.js";

const WHEN = [
  ["once", "Once now", "", "Once now"],
  ["morning", "Every morning", "0 7 * * *", "Every morning (07:00 UTC on the runner)"],
  ["hourly", "Every hour", "0 * * * *", "Every hour (at :00 UTC on the runner)"],
  ["cron", "Custom cron", "", ""],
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
      Number(c.maxTokens || 0).toLocaleString() + " tokens, up to $" + Number(c.maxCostUSD || 0).toFixed(2))),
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

  const box = h("textarea", {
    class: "home-box", rows: "4",
    placeholder: "Read the failing checks from Monday morning and tell me what broke.",
    "aria-label": "What should the agent do?",
  });
  const runnerSel = h("select", { "aria-label": "Which runner runs it" });
  const provSel = h("select", { "aria-label": "Which model connection it uses" });
  const modelSel = h("select", { "aria-label": "Which model" });
  const whenSel = h("select", { "aria-label": "When it runs" },
    WHEN.map(([id, label]) => h("option", { value: id }, label)));
  const cronBox = h("input", {
    type: "text", class: "home-cron", placeholder: "15 4 * * 1", hidden: true,
    "aria-label": "Cron expression, in UTC on the runner",
  });
  const create = h("button", {
    class: "primary home-create", type: "button", onclick: () => start(),
  }, "Create agent");
  const choices = h("div", { class: "home-choices" });
  const cards = h("div", { class: "home-cards" });

  whenSel.addEventListener("change", () => { cronBox.hidden = whenSel.value !== "cron"; });
  provSel.addEventListener("change", () => fillModels());
  // A long model name is cut by the select; its full name is the hover.
  const titleModel = () => { modelSel.title = modelSel.value; };
  modelSel.addEventListener("change", titleModel);

  // Each choice is a block: its name above the control, so the row lines up
  // and each one is still readable when the page wraps.
  // where names its cell in the fixed grid (style.css), so a long model
  // name never moves another choice.
  const choice = (where, label, ...controls) => h("div", { class: "home-choice " + where },
    h("span", { class: "home-label" }, label),
    h("div", { class: "home-control" }, ...controls));

  root.replaceChildren(
    h("div", { class: "home-wrap" },
      h("h1", { class: "home-title" }, "What should an agent do?"),
      box,
      choices,
      cards));

  async function load() {
    // One source that cannot be read must not take the page with it. A
    // broken models.yaml used to leave a heading and a box and nothing else;
    // now the choices that do work and the cards that do answer stay, and
    // what failed is said where it belongs.
    // The shell polls the same answer for the sidebar and the agent list.
    // When it already holds one, asking every runner again would only fan
    // the same work out twice.
    const seeded = (deps.agentsNow && deps.agentsNow()) || null;
    const [r, p, a] = await Promise.allSettled([
      api("GET", "/api/runners"),
      api("GET", "/api/providers"),
      seeded ? Promise.resolve(seeded) : api("GET", "/api/agents"),
    ]);
    runnersFailed = r.status === "rejected";
    providersFailed = p.status === "rejected";
    agentsFailed = a.status === "rejected";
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
    drawCards(agents, (pay && pay.today) || null, (pay && pay.errors) || {}, agentsFailed);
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
    modelSel.replaceChildren(...models.map((m) => h("option", { value: m }, m)));
    titleModel();
    drawChoices();
  }

  // The model is chosen, never typed: a newcomer should not have to know a
  // model's name, and a name that is wrong fails later, in a VM. Writing one
  // by hand stays possible - in the form, where every field is explained.
  function drawChoices() {
    const blocks = [
      runnersFailed
        ? h("div", { class: "home-choice runner" },
          h("span", { class: "home-label" }, "Runs on"),
          h("p", { class: "muted home-hint" }, "The runners could not be read."))
        : choice("runner", "Runs on", runnerSel),
      choice("provider", "Model connection", provSel),
      models.length > 0
        ? choice("model", "Model", modelSel, ...modelExtras())
        : h("div", { class: "home-choice model" },
          h("span", { class: "home-label" }, "Model"),
          h("p", { class: "muted home-hint" }, ...modelHint())),
      choice("when", "When", whenSel, cronBox),
    ];
    if (models.length > 0) blocks.push(create);
    choices.replaceChildren(...blocks);
  }

  function drawCards(agents, today, errors, unreadable) {
    if (unreadable) {
      cards.replaceChildren(
        h("div", { class: "card" }, h("h2", {}, "Waiting for you"),
          h("p", { class: "muted" }, "It cannot be told: the Control Center did not answer.")),
        h("div", { class: "card" }, h("h2", {}, "Today"),
          h("p", { class: "muted" }, "Today cannot be read.")));
      return;
    }
    const waiting = agents.filter((x) => x.status === "needs_you").length;
    const first = agents.find((x) => x.status === "needs_you");
    const wait = waiting === 0
      ? h("p", {}, "Nothing waits for you.")
      : h("p", {}, h("a", { href: "#/agent/" + encodeURIComponent(first.name) },
        plural(waiting, "agent") + " wait for you"));
    const silent = Object.keys(errors || {}).length > 0;
    let spend;
    if (!today || !today.known) {
      spend = h("p", { class: "muted" }, "What today cost is not known: a model has no price."
        + (today && today.tokens > 0 ? " " + plural(today.tokens, "token") + " were counted." : ""));
    } else {
      spend = h("p", {}, "Spent today $" + today.costUSD.toFixed(2)
        + (silent ? " — a runner did not answer, so its runs are not in this." : ""));
    }
    cards.replaceChildren(
      h("div", { class: "card" }, h("h2", {}, "Waiting for you"), wait),
      h("div", { class: "card" }, h("h2", {}, "Today"), spend));
  }

  // Said out loud when the models on offer did not come from the connection
  // that was chosen: whose models these are, and which one stayed silent.
  function modelExtras() {
    if (!fellBackFrom) return [];
    return [h("p", { class: "muted home-hint" },
      "Models from " + provSel.value + ": " + fellBackFrom + " did not list any.")];
  }

  // Why nothing can be chosen, in the words a person can act on.
  function modelHint() {
    const form = h("a", { href: "#/new" }, "write the agent in the form");
    if (providersFailed) {
      return ["The model connections could not be read, so no model can be chosen. "
        + "The settings page says what is wrong with them."];
    }
    if (providers.length === 0) {
      return ["No model connection is set up yet. Add one under Settings, or ", form, " instead."];
    }
    if (providers.length > 1) {
      return ["This connection did not list its models, so nothing can be chosen. Pick ",
        h("em", {}, "another connection"), " above, or ", form, " instead."];
    }
    return ["This connection did not list its models, so nothing can be chosen. ", form, " instead."];
  }

  function chosenProvider() {
    return providers.find((x) => x.name === provSel.value) || providers[0];
  }

  function whenText(doc) {
    if (!doc.spec.trigger) return "Once now";
    const row = WHEN.find((w) => w[0] === whenSel.value);
    const cron = doc.spec.trigger.schedule;
    if (row && row[3] && whenSel.value !== "cron") return row[3];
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
      say("No runner answers, so nothing can start. Add one under Settings.", true);
      return;
    }
    const provider = chosenProvider();
    if (!provider) {
      say("Add a model connection under Settings first, then come back here.", true);
      return;
    }
    const model = modelSel.value.trim();
    if (!model) {
      say("This connection did not list its models, so Home cannot choose one.", true);
      return;
    }
    const doc = buildDoc({
      sentence,
      target: picked.target,
      provider,
      model,
      when: whenSel.value,
      cron: cronBox.value,
    });
    // The name comes from the first words, so two similar sentences collide.
    // Overwriting an agent nobody is looking at is not a fair trade.
    if (names.has(doc.metadata.name)) {
      say("An agent called " + doc.metadata.name + " already exists. Change the first words " +
        "of the sentence, or open the form and name it yourself.", true);
      return;
    }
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
  async function save(yaml) {
    await api("PUT", "/api/harnesses", { yaml });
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
        " - you can start it from its page.", true);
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
    drawCards(agents, (payload && payload.today) || null, (payload && payload.errors) || {}, false);
  }

  return { root, load, set };
}
