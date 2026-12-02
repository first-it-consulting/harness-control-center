// Home: one question, one box, and the three choices that decide what the
// agent may touch. What it builds is a harness like any other - the same
// check endpoint and the same confirmation stand in front of it, so the
// easy path is not the unsafe one.

// WHEN are the ways an agent can be started. The cron behind each is said
// out loud in the confirmation, because "every morning" is not a contract.
const WHEN = [
  ["once", "Once now", ""],
  ["morning", "Every morning", "0 7 * * *"],
  ["hourly", "Every hour", "0 * * * *"],
  ["cron", "Custom cron", ""],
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
  return (take.join("-").replace(/-+$/, "").slice(0, 40)) || "agent";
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
    kind: "Harness",
    metadata: {
      name: nameFrom(o.sentence),
      description: o.sentence.trim().slice(0, 80),
    },
    spec,
  };
}

export function homeView(deps, opts) {
  const { h, api, plural, openConfirm, go, say, fail } = deps;
  const root = opts.root;
  let runners = [];
  let providers = [];
  let models = [];
  let byTarget = {};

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
    "aria-label": "Cron expression, in UTC",
  });
  whenSel.addEventListener("change", () => {
    cronBox.hidden = whenSel.value !== "cron";
  });
  const create = h("button", {
    class: "primary home-create", type: "button",
    onclick: () => start(),
  }, "Create agent");
  const cards = h("div", { class: "home-cards" });

  provSel.addEventListener("change", () => fillModels());

  // The connection may not answer, or may have no list: then the model is
  // typed, because a person who knows their model should not be blocked.
  const modelBox = h("input", { type: "text", class: "home-model", placeholder: "model name", hidden: true, "aria-label": "Model name" });

  // Each choice is a block: its name above the control, so the row lines up
  // and each one is still readable when the page is narrow.
  const choice = (label, ...controls) => h("div", { class: "home-choice" },
    h("span", { class: "home-label" }, label),
    h("div", { class: "home-control" }, ...controls));

  root.replaceChildren(
    h("div", { class: "head" }, h("h1", {}, "What should an agent do?")),
    box,
    h("div", { class: "home-choices" },
      choice("Runs on", runnerSel),
      choice("Model", provSel),
      choice("Model name", modelSel, modelBox),
      choice("When", whenSel, cronBox),
      create),
    cards);

  async function load() {
    const [r, p, a] = await Promise.all([
      api("GET", "/api/runners"),
      api("GET", "/api/providers"),
      api("GET", "/api/agents"),
    ]);
    // /api/runners answers with the list itself, not an object around it.
    runners = (Array.isArray(r) ? r : []).slice();
    providers = ((p && p.providers) || []).filter((x) => !x.disabled);
    byTarget = {};
    runnerSel.replaceChildren(...runners.map((x) => {
      const live = Boolean(x.status);
      const value = live ? x.status.target : x.name;
      if (live) byTarget[value] = x.name;
      return h("option", { value, disabled: !live }, live ? x.name : x.name + " (does not answer)");
    }));
    provSel.replaceChildren(...providers.map((x) => h("option", { value: x.name }, x.name)));
    drawCards((a && a.agents) || [], (a && a.today) || null);
    await fillModels();
  }

  async function fillModels() {
    models = [];
    const name = provSel.value;
    if (name) {
      try {
        const d = await api("POST", "/api/providers/" + encodeURIComponent(name) + "/models");
        models = ((d && d.models) || []).map((m) => (typeof m === "string" ? m : m.name)).filter(Boolean);
      } catch {
        models = [];
      }
    }
    modelSel.replaceChildren(...models.map((m) => h("option", { value: m }, m)));
    modelSel.hidden = models.length === 0;
    modelBox.hidden = models.length !== 0;
  }

  function drawCards(agents, today) {
    const waiting = agents.filter((a) => a.status === "needs_you").length;
    const wait = waiting === 0
      ? h("p", {}, "Nothing waits for you.")
      : h("p", {}, h("a", { href: "#/agent/" + encodeURIComponent(agents.find((a) => a.status === "needs_you").name) },
        plural(waiting, "agent") + " wait for you"));
    const spend = !today || !today.known
      ? h("p", { class: "muted" }, "What today cost is not known: a model has no price.")
      : h("p", {}, "Spent today $" + today.costUSD.toFixed(2));
    cards.replaceChildren(
      h("div", { class: "card" }, h("h2", {}, "Waiting for you"), wait),
      h("div", { class: "card" }, h("h2", {}, "Today"), spend));
  }

  function chosenProvider() {
    return providers.find((x) => x.name === provSel.value) || providers[0];
  }

  async function start() {
    const sentence = box.value.trim();
    if (!sentence) {
      say("Write what the agent should do first.", true);
      box.focus();
      return;
    }
    if (!runnerSel.value || !byTarget[runnerSel.value]) {
      say("No runner answers, so nothing can start. Add one under Settings.", true);
      return;
    }
    const model = (modelSel.hidden ? modelBox.value : modelSel.value).trim();
    if (!model) {
      say("Choose or type the model this agent should use.", true);
      return;
    }
    const doc = buildDoc({
      sentence,
      target: runnerSel.value,
      provider: chosenProvider(),
      model,
      when: whenSel.value,
      cron: cronBox.value,
    });
    let enc;
    try {
      // The Control Center writes the YAML and checks it, so what is shown
      // below is the file that would be saved.
      enc = await api("POST", "/api/harness/encode", { doc });
    } catch (err) {
      fail(err);
      return;
    }
    openConfirm(enc.check, {
      onStart: () => saveAndRun(enc.yaml, enc.check),
      onEdit: () => saveAndEdit(enc.yaml, enc.check),
    });
  }

  // The library is saved with PUT: the harness names itself in its metadata.
  async function save(yaml) {
    await api("PUT", "/api/harnesses", { yaml });
  }

  async function saveAndRun(yaml, c) {
    try {
      await save(yaml);
      await api("POST", "/api/runs", { runner: byTarget[runnerSel.value], yaml, confirmed: true });
      go("#/agent/" + encodeURIComponent(c.name));
    } catch (err) {
      fail(err);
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

  return { root, load };
}
